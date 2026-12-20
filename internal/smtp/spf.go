package smtp

import (
	"container/list"
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/dns"
)

// txtResolver is the lookup the SPF checker needs; *net.Resolver implements it.
type txtResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// SPFChecker looks up a domain's SPF record with a timeout and caches the
// result. Spam scoring used to call net.LookupTXT with no timeout for every
// message, so a slow or hostile sender domain stalled a processing worker
// for as long as the system resolver waited, and a flood from one domain
// repeated the same lookup for every message.
type SPFChecker struct {
	resolver txtResolver
	timeout  time.Duration
	cache    *ttlLRU
}

// NewSPFChecker builds a checker; resolver nil means net.DefaultResolver.
func NewSPFChecker(resolver txtResolver, timeout time.Duration, cacheSize int, ttl time.Duration) *SPFChecker {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &SPFChecker{resolver: resolver, timeout: timeout, cache: newTTLLRU(cacheSize, ttl)}
}

// Record returns the domain's "v=spf1" record. ok is false when there is
// none or it could not be determined. Definitive answers (a record, no SPF
// record, NXDOMAIN) are cached; transient failures are not.
func (c *SPFChecker) Record(ctx context.Context, domain string) (record string, ok bool) {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if domain == "" || len(domain) > 253 || strings.ContainsAny(domain, " \t\r\n/\\") {
		return "", false
	}
	if v, hit := c.cache.get(domain); hit {
		return v, v != ""
	}
	lctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	txts, err := c.resolver.LookupTXT(lctx, domain)
	if err != nil {
		if dns.IsDefinitiveNegative(err) {
			c.cache.put(domain, "")
		}
		return "", false
	}
	for _, t := range txts {
		if strings.HasPrefix(strings.ToLower(t), "v=spf1") {
			c.cache.put(domain, t)
			return t, true
		}
	}
	c.cache.put(domain, "")
	return "", false
}

// ttlLRU is a small fixed-capacity LRU cache with per-entry expiry.
type ttlLRU struct {
	mu    sync.Mutex
	cap   int
	ttl   time.Duration
	ll    *list.List
	items map[string]*list.Element
	now   func() time.Time
}

type lruEntry struct {
	key     string
	value   string
	expires time.Time
}

func newTTLLRU(capacity int, ttl time.Duration) *ttlLRU {
	if capacity <= 0 {
		capacity = 1000
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &ttlLRU{cap: capacity, ttl: ttl, ll: list.New(), items: map[string]*list.Element{}, now: time.Now}
}

func (c *ttlLRU) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return "", false
	}
	e := el.Value.(*lruEntry)
	if c.now().After(e.expires) {
		c.ll.Remove(el)
		delete(c.items, key)
		return "", false
	}
	c.ll.MoveToFront(el)
	return e.value, true
}

func (c *ttlLRU) put(key, value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		e := el.Value.(*lruEntry)
		e.value, e.expires = value, c.now().Add(c.ttl)
		c.ll.MoveToFront(el)
		return
	}
	c.items[key] = c.ll.PushFront(&lruEntry{key: key, value: value, expires: c.now().Add(c.ttl)})
	for c.ll.Len() > c.cap {
		oldest := c.ll.Back()
		c.ll.Remove(oldest)
		delete(c.items, oldest.Value.(*lruEntry).key)
	}
}

func (c *ttlLRU) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}
