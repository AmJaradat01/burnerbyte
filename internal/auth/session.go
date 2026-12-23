package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// Lockout throttles password guessing in Redis.
//
// It used to count failures per user ID and lock the whole account after
// max_attempts. That let anyone lock any user out from anywhere by typing
// wrong passwords for their address, and — because only existing accounts
// were counted — answering "locked" for real addresses and "invalid
// password" forever for unknown ones revealed which addresses had accounts.
//
// Failures are now counted per (address, client IP) and, separately, per
// address across all IPs:
//
//   - max_attempts failures from one IP lock that IP out of that address.
//   - account_max_attempts failures in total lock the address for every IP
//     that has not signed in to it successfully before. IPs with a recent
//     successful sign-in ("trusted" for trusted_ip_ttl) keep working, so a
//     distributed attack cannot lock the owner out of their usual network.
//
// Keys are derived from the normalised address, not the user ID, so unknown
// addresses are throttled exactly like real ones. The address and IP are
// hashed so no personal data is stored in Redis key names.
type Lockout struct {
	rdb    *redis.Client
	policy func() config.LockoutConfig
}

// NewLockout builds a lockout with a fixed policy.
func NewLockout(rdb *redis.Client, maxAttempts int, duration time.Duration) *Lockout {
	p := config.LockoutConfig{MaxAttempts: maxAttempts, Duration: duration}
	return &Lockout{rdb: rdb, policy: func() config.LockoutConfig { return p }}
}

// NewLockoutWithPolicy builds a lockout that reads its policy on every call,
// so changes made at runtime (admin settings) apply immediately.
func NewLockoutWithPolicy(rdb *redis.Client, policy func() config.LockoutConfig) *Lockout {
	return &Lockout{rdb: rdb, policy: policy}
}

// Default derived limits when the policy leaves them unset.
const (
	defaultAccountAttemptsFactor = 4
	defaultTrustedIPTTL          = 30 * 24 * time.Hour
)

type lockoutLimits struct {
	perIP      int
	perAccount int
	duration   time.Duration
	trustedTTL time.Duration
}

func (l *Lockout) limits() lockoutLimits {
	p := l.policy()
	lim := lockoutLimits{perIP: p.MaxAttempts, perAccount: p.AccountMaxAttempts, duration: p.Duration, trustedTTL: p.TrustedIPTTL}
	if lim.perIP <= 0 {
		lim.perIP = 5
	}
	if lim.duration <= 0 {
		lim.duration = 15 * time.Minute
	}
	if lim.perAccount <= 0 {
		lim.perAccount = lim.perIP * defaultAccountAttemptsFactor
	}
	if lim.perAccount < lim.perIP {
		lim.perAccount = lim.perIP
	}
	if lim.trustedTTL <= 0 {
		lim.trustedTTL = defaultTrustedIPTTL
	}
	return lim
}

func lockoutDigest(kind, v string) string {
	sum := sha256.Sum256([]byte(kind + ":" + v))
	return hex.EncodeToString(sum[:16])
}

type lockoutKeys struct {
	pairAttempts, pairLocked, acctAttempts, acctLocked, trusted string
}

func lockoutKeysFor(email, ip string) lockoutKeys {
	subj := lockoutDigest("email", strings.ToLower(strings.TrimSpace(email)))
	ipk := lockoutDigest("ip", ip)
	return lockoutKeys{
		pairAttempts: "lockout:v2:pair:" + subj + ":" + ipk + ":attempts",
		pairLocked:   "lockout:v2:pair:" + subj + ":" + ipk + ":locked",
		acctAttempts: "lockout:v2:acct:" + subj + ":attempts",
		acctLocked:   "lockout:v2:acct:" + subj + ":locked",
		trusted:      "lockout:v2:trusted:" + subj + ":" + ipk,
	}
}

// Check reports whether password attempts for email from ip are currently
// refused, and for how long.
//
// Check, RecordFailure and RecordSuccess read and count without reserving:
// a check-then-count caller lets concurrent attempts through. Password
// checks use Reserve and the Attempt it returns instead.
func (l *Lockout) Check(ctx context.Context, email, ip string) (bool, time.Duration, error) {
	if l == nil || l.rdb == nil {
		return false, 0, nil
	}
	k := lockoutKeysFor(email, ip)
	pipe := l.rdb.Pipeline()
	pairTTL := pipe.PTTL(ctx, k.pairLocked)
	acctTTL := pipe.PTTL(ctx, k.acctLocked)
	trusted := pipe.Exists(ctx, k.trusted)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return false, 0, err
	}
	if d := pairTTL.Val(); d > 0 {
		return true, d, nil
	}
	if d := acctTTL.Val(); d > 0 && trusted.Val() == 0 {
		return true, d, nil
	}
	return false, 0, nil
}

// RecordFailure counts a failed password attempt for email from ip.
func (l *Lockout) RecordFailure(ctx context.Context, email, ip string) (FailureResult, error) {
	var res FailureResult
	if l == nil || l.rdb == nil {
		return res, nil
	}
	lim := l.limits()
	k := lockoutKeysFor(email, ip)

	pairCount, err := l.incrWithWindow(ctx, k.pairAttempts, lim.duration)
	if err != nil {
		return res, err
	}
	acctCount, err := l.incrWithWindow(ctx, k.acctAttempts, lim.duration)
	if err != nil {
		return res, err
	}

	if pairCount >= int64(lim.perIP) {
		pipe := l.rdb.TxPipeline()
		pipe.Set(ctx, k.pairLocked, "1", lim.duration)
		pipe.Del(ctx, k.pairAttempts)
		if _, err := pipe.Exec(ctx); err != nil {
			return res, err
		}
		res.Locked = true
	}
	if acctCount >= int64(lim.perAccount) {
		// SET NX so the notification fires once per lock period. redis.Nil
		// means the key already existed: the account is locked already.
		reply, err := l.rdb.SetArgs(ctx, k.acctLocked, "1", redis.SetArgs{Mode: "NX", TTL: lim.duration}).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return res, err
		}
		if reply == "OK" {
			res.AccountLocked = true
			l.rdb.Del(ctx, k.acctAttempts)
		}
		trusted, _ := l.rdb.Exists(ctx, k.trusted).Result()
		if trusted == 0 {
			res.Locked = true
		}
	}
	return res, nil
}

// reserveAttemptScript counts one password attempt for an address from an
// IP before the password is checked, so concurrent attempts each get a
// distinct number and those past a limit are refused without a check.
//
// KEYS: pairAttempts, pairLocked, acctAttempts, acctLocked, trusted.
// ARGV: perIP, perAccount, window in ms.
//
// It answers {0, ms} when the attempt is refused for ms more, or
// {1, pairN, acctN} with the attempt's numbers. A refusal undoes its own
// counts, so the counters hold only attempts that were (or are being)
// checked. The rules are those of Check and RecordFailure: a pair lock or
// perIP attempts from this IP refuse this IP; an account lock or
// perAccount attempts in total refuse every IP that is not trusted.
var reserveAttemptScript = redis.NewScript(`
local pttl = redis.call('PTTL', KEYS[2])
if pttl > 0 then return {0, pttl} end
local trusted = redis.call('EXISTS', KEYS[5]) == 1
pttl = redis.call('PTTL', KEYS[4])
if pttl > 0 and not trusted then return {0, pttl} end
local function incr(key)
  local n = redis.call('INCR', key)
  local ttl = redis.call('PTTL', key)
  if n == 1 or ttl < 0 then redis.call('PEXPIRE', key, ARGV[3]) end
  return n
end
local pairN = incr(KEYS[1])
if pairN > tonumber(ARGV[1]) then
  redis.call('DECR', KEYS[1])
  return {0, tonumber(ARGV[3])}
end
local acctN = incr(KEYS[3])
if acctN > tonumber(ARGV[2]) and not trusted then
  redis.call('DECR', KEYS[3])
  redis.call('DECR', KEYS[1])
  return {0, tonumber(ARGV[3])}
end
return {1, pairN, acctN}
`)

// failAttemptScript records that a reserved attempt had a wrong password.
// The attempt whose number reached a limit sets that lock (SET NX, so each
// lock is reported once, by the attempt that set it) and clears its counter.
//
// KEYS as reserveAttemptScript. ARGV: pairN, acctN, perIP, perAccount,
// window in ms. Answers {locked, pairTripped, acctTripped}.
var failAttemptScript = redis.NewScript(`
local locked, pairTripped, acctTripped = 0, 0, 0
if tonumber(ARGV[1]) >= tonumber(ARGV[3]) then
  if redis.call('SET', KEYS[2], '1', 'PX', ARGV[5], 'NX') then pairTripped = 1 end
  redis.call('DEL', KEYS[1])
  locked = 1
end
if tonumber(ARGV[2]) >= tonumber(ARGV[4]) then
  if redis.call('SET', KEYS[4], '1', 'PX', ARGV[5], 'NX') then
    acctTripped = 1
    redis.call('DEL', KEYS[3])
  end
  if redis.call('EXISTS', KEYS[5]) == 0 then locked = 1 end
end
return {locked, pairTripped, acctTripped}
`)

// succeedAttemptScript records that a reserved attempt had the right
// password: as RecordSuccess, this IP's failures and lock are cleared and
// the IP becomes trusted for the address. The attempt is also taken back
// off the account-wide counter (ARGV[2] = 1 when it was counted), which
// before reservations only ever counted failures.
var succeedAttemptScript = redis.NewScript(`
redis.call('DEL', KEYS[1], KEYS[2])
redis.call('SET', KEYS[5], '1', 'PX', ARGV[1])
if ARGV[2] == '1' then
  local n = tonumber(redis.call('GET', KEYS[3]) or '0')
  if n > 0 then redis.call('DECR', KEYS[3]) end
end
return 1
`)

// releaseAttemptScript takes back a reservation whose password was never
// checked (the request failed or was refused for another reason).
var releaseAttemptScript = redis.NewScript(`
for i = 1, 2 do
  local n = tonumber(redis.call('GET', KEYS[i]) or '0')
  if n > 0 then redis.call('DECR', KEYS[i]) end
end
return 1
`)

// Attempt is one password attempt reserved with Reserve. Exactly one of
// Failed, Succeeded or Release should follow; later calls do nothing.
type Attempt struct {
	l            *Lockout
	k            lockoutKeys
	lim          lockoutLimits
	pairN, acctN int64
	counted      bool
	done         bool
}

// Reserve counts a password attempt for email from ip before the password
// is checked, atomically. It returns a non-nil Attempt when the password
// may be checked, or locked with how long to wait when it may not. The
// threshold is enforced at reservation, so a burst of concurrent attempts
// gets at most max_attempts password checks per IP (and account_max_attempts
// in total from IPs that are not trusted), however many it sends.
//
// When Redis fails the attempt is allowed, as Check allows it, and err says
// why; the returned Attempt then counts nothing.
func (l *Lockout) Reserve(ctx context.Context, email, ip string) (a *Attempt, locked bool, retryAfter time.Duration, err error) {
	a = &Attempt{l: l}
	if l == nil || l.rdb == nil {
		return a, false, 0, nil
	}
	a.lim = l.limits()
	a.k = lockoutKeysFor(email, ip)
	win := a.lim.duration.Milliseconds()
	if win < 1 {
		win = 1
	}
	res, err := reserveAttemptScript.Run(ctx, l.rdb,
		[]string{a.k.pairAttempts, a.k.pairLocked, a.k.acctAttempts, a.k.acctLocked, a.k.trusted},
		a.lim.perIP, a.lim.perAccount, win).Int64Slice()
	if err == nil && (len(res) < 2 || (res[0] == 1 && len(res) != 3)) {
		err = errors.New("lockout: unexpected reserve script reply")
	}
	if err != nil {
		return a, false, 0, err
	}
	if res[0] == 0 {
		return nil, true, time.Duration(res[1]) * time.Millisecond, nil
	}
	a.pairN, a.acctN, a.counted = res[1], res[2], true
	return a, false, 0, nil
}

// FailureResult describes what a recorded failure triggered.
type FailureResult struct {
	// Locked is true when this IP is now refused for this address.
	Locked bool
	// AccountLocked is true when this failure tripped the account-wide
	// threshold (reported once, when it happens).
	AccountLocked bool
	// IPLocked is true when this failure tripped the lock for this IP on
	// this address (reported once, when it happens). Set by Attempt.Failed.
	IPLocked bool
	// RetryAfter is how long a lock this failure set lasts.
	RetryAfter time.Duration
}

// Tripped reports whether this failure set a lock.
func (r FailureResult) Tripped() bool { return r.IPLocked || r.AccountLocked }

// Failed records that the attempt's password was wrong. The attempt whose
// number reached a threshold sets the lock, and only that one reports it.
func (a *Attempt) Failed(ctx context.Context) (FailureResult, error) {
	var res FailureResult
	if a == nil || a.done || !a.counted {
		return res, nil
	}
	a.done = true
	win := a.lim.duration.Milliseconds()
	if win < 1 {
		win = 1
	}
	out, err := failAttemptScript.Run(ctx, a.l.rdb,
		[]string{a.k.pairAttempts, a.k.pairLocked, a.k.acctAttempts, a.k.acctLocked, a.k.trusted},
		a.pairN, a.acctN, a.lim.perIP, a.lim.perAccount, win).Int64Slice()
	if err != nil {
		return res, err
	}
	if len(out) != 3 {
		return res, errors.New("lockout: unexpected failure script reply")
	}
	res.Locked, res.IPLocked, res.AccountLocked = out[0] == 1, out[1] == 1, out[2] == 1
	if res.Tripped() {
		res.RetryAfter = a.lim.duration
	}
	return res, nil
}

// Succeeded records that the attempt's password was right: this IP's
// failures and lock are cleared and the IP is trusted for the address, as
// RecordSuccess does.
func (a *Attempt) Succeeded(ctx context.Context) error {
	if a == nil || a.done || a.l == nil || a.l.rdb == nil {
		return nil
	}
	a.done = true
	// An attempt Redis failed to count still clears this IP's failures and
	// trusts it, but takes nothing back off the account counter.
	counted := "0"
	if a.counted {
		counted = "1"
	}
	return succeedAttemptScript.Run(ctx, a.l.rdb,
		[]string{a.k.pairAttempts, a.k.pairLocked, a.k.acctAttempts, a.k.acctLocked, a.k.trusted},
		a.lim.trustedTTL.Milliseconds(), counted).Err()
}

// Release takes back an attempt whose password was not checked.
func (a *Attempt) Release(ctx context.Context) error {
	if a == nil || a.done || !a.counted {
		return nil
	}
	a.done = true
	return releaseAttemptScript.Run(ctx, a.l.rdb, []string{a.k.pairAttempts, a.k.acctAttempts}).Err()
}

// incrWindowScript counts one failure in a fixed window atomically: it
// increments the counter, starts the window when the key is new (and
// repairs a counter that has no expiry), and returns the count with the
// window's remaining milliseconds. A separate INCR then EXPIRE left a gap: a
// failure between them (Redis restart, timeout, cancelled context) produced
// a counter that never expired, so the address or IP stayed locked out for
// good once it reached the limit. Same shape as the rate limiter's
// fixedWindowScript in internal/middleware.
var incrWindowScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if n == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {n, ttl}
`)

// incrWithWindow counts one event under key in a window that starts with
// the first event, and returns the count and the time left in the window.
func (l *Lockout) incrWithWindow(ctx context.Context, key string, window time.Duration) (int64, error) {
	n, _, err := incrWindow(ctx, l.rdb, key, window)
	return n, err
}

// incrWindow runs incrWindowScript. The window is at least one millisecond:
// PEXPIRE with zero would delete the key and lose the count.
func incrWindow(ctx context.Context, rdb redis.Scripter, key string, window time.Duration) (int64, time.Duration, error) {
	ms := window.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	res, err := incrWindowScript.Run(ctx, rdb, []string{key}, ms).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	if len(res) != 2 {
		return 0, 0, errors.New("lockout: unexpected counter script reply")
	}
	return res[0], time.Duration(res[1]) * time.Millisecond, nil
}

func reauthFailuresKey(sessionID string) string {
	return "lockout:v2:reauth:" + lockoutDigest("session", sessionID) + ":failures"
}

// RecordReauthAttempt counts a password re-verification attempt
// (confirming a password change, account deletion or org deletion) on one
// session and returns its number within the lockout window. It runs before
// the password is checked, in one atomic script, so concurrent attempts each
// get a distinct number and the caller can refuse those past its limit
// without checking them. The window starts with the first attempt;
// ResetReauthFailures (after a correct password) clears it.
func (l *Lockout) RecordReauthAttempt(ctx context.Context, sessionID string) (int64, error) {
	if l == nil || l.rdb == nil {
		return 0, nil
	}
	n, _, err := incrWindow(ctx, l.rdb, reauthFailuresKey(sessionID), l.limits().duration)
	return n, err
}

// ResetReauthFailures clears the session's re-verification attempts after a
// correct password.
func (l *Lockout) ResetReauthFailures(ctx context.Context, sessionID string) error {
	if l == nil || l.rdb == nil {
		return nil
	}
	return l.rdb.Del(ctx, reauthFailuresKey(sessionID)).Err()
}

// RecordSuccess clears this IP's failures for email and marks the IP as
// trusted for the address, exempting it from the account-wide lock.
func (l *Lockout) RecordSuccess(ctx context.Context, email, ip string) error {
	if l == nil || l.rdb == nil {
		return nil
	}
	lim := l.limits()
	k := lockoutKeysFor(email, ip)
	pipe := l.rdb.TxPipeline()
	pipe.Del(ctx, k.pairAttempts, k.pairLocked)
	pipe.Set(ctx, k.trusted, "1", lim.trustedTTL)
	_, err := pipe.Exec(ctx)
	return err
}

// ResetAccount lifts the account-wide lock for email, e.g. after the owner
// proved control of the address by resetting the password. Per-IP locks
// expire on their own.
func (l *Lockout) ResetAccount(ctx context.Context, email string) error {
	if l == nil || l.rdb == nil {
		return nil
	}
	k := lockoutKeysFor(email, "")
	return l.rdb.Del(ctx, k.acctAttempts, k.acctLocked).Err()
}
