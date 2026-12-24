package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// ProbePrefix holds the objects a connection test writes. It is outside
// the attachments/ prefix the orphan sweep scans, and every probe deletes
// its object before it returns.
const ProbePrefix = ".burnerbyte-probe/"

// ProbeStep is one stage of a connection test.
type ProbeStep struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// ProbeResult is the outcome of a connection test. OK only when every step
// passed.
type ProbeResult struct {
	OK      bool        `json:"ok"`
	Message string      `json:"message"`
	Steps   []ProbeStep `json:"steps"`
}

// Probe tests a provider for real: it checks the bucket, then puts a small
// object, reads it back and compares it, finds it in a listing, deletes it
// and confirms it is gone. Errors are passed through redact before they are
// recorded, so a provider error that echoes a credential cannot carry it
// into the result.
func Probe(ctx context.Context, p Provider, redact func(string) string) ProbeResult {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	var res ProbeResult
	failed := false
	step := func(name string, fn func(context.Context) error) {
		if failed {
			return
		}
		sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		t0 := time.Now()
		err := fn(sctx)
		s := ProbeStep{Name: name, OK: err == nil, DurationMS: time.Since(t0).Milliseconds()}
		if err != nil {
			s.Error = truncate(redact(err.Error()), 500)
			failed = true
		}
		res.Steps = append(res.Steps, s)
	}

	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	key := ProbePrefix + hex.EncodeToString(nonce)
	payload := []byte("burnerbyte storage probe " + hex.EncodeToString(nonce) + "\n")
	put := false

	step("bucket", p.ValidateBucket)
	step("put", func(c context.Context) error {
		if err := p.Put(c, key, bytes.NewReader(payload), int64(len(payload)), "text/plain"); err != nil {
			return err
		}
		put = true
		return nil
	})
	step("get", func(c context.Context) error {
		r, info, err := p.Get(c, key)
		if err != nil {
			return err
		}
		defer r.Close()
		got, err := io.ReadAll(io.LimitReader(r, int64(len(payload))+1))
		if err != nil {
			return err
		}
		if !bytes.Equal(got, payload) {
			return fmt.Errorf("read back %d bytes that differ from the %d written", len(got), len(payload))
		}
		if info.Size != int64(len(payload)) {
			return fmt.Errorf("reported size %d, wrote %d", info.Size, len(payload))
		}
		return nil
	})
	step("list", func(c context.Context) error {
		page, _, err := p.List(c, ProbePrefix, "", 1000)
		if err != nil {
			return err
		}
		for _, o := range page {
			if o.Key == key {
				return nil
			}
		}
		return errors.New("the object written was not in the listing")
	})
	step("delete", func(c context.Context) error {
		if err := p.Delete(c, key); err != nil {
			return err
		}
		put = false
		if _, err := p.Stat(c, key); !IsNotFound(err) {
			if err == nil {
				return errors.New("the object is still there after delete")
			}
			return err
		}
		return nil
	})
	if put {
		// A later step failed: do not leave the probe object behind.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		_ = p.Delete(cctx, key)
		cancel()
	}
	res.OK = !failed
	if res.OK {
		res.Message = "Connected: wrote, read, listed and deleted a test object"
	} else {
		last := res.Steps[len(res.Steps)-1]
		res.Message = fmt.Sprintf("The %s step failed: %s", last.Name, last.Error)
	}
	return res
}

// Redactor returns a function that replaces every secret value of sec in a
// message. Provider errors sometimes echo a request URL, and an Azure SAS
// token travels in the query string.
func Redactor(sec ProviderSecret) func(string) string {
	var vals []string
	for _, v := range []string{sec.SecretAccessKey, sec.SessionToken, sec.AccountKey, sec.SASToken, sec.ConnectionString, sec.ServiceAccountJSON} {
		if len(v) >= 4 {
			vals = append(vals, v)
		}
	}
	return func(s string) string {
		for _, v := range vals {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
		if i := strings.Index(s, "sig="); i >= 0 {
			end := strings.IndexAny(s[i:], "& \"'")
			if end < 0 {
				end = len(s) - i
			}
			s = s[:i] + "sig=[redacted]" + s[i+end:]
		}
		return s
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
