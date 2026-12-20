package smtp

import (
	"runtime"
	"strings"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// Limits is SMTPConfig with every zero value replaced by its default, so the
// listener and server never run unbounded because a key was left unset.
type Limits struct {
	MaxSize             int64
	MaxConnections      int
	MaxConnectionsPerIP int
	IdleTimeout         time.Duration
	DataTimeout         time.Duration
	SessionTimeout      time.Duration
	MaxCommands         int
	MaxRecipients       int
	MaxCommandLine      int
	MaxDataLine         int
	RejectBareLF        bool
	MaxMIMEDepth        int
	MaxMIMEParts        int
	ParseTimeout        time.Duration
	ParseWorkers        int
	QueueSize           int
	QueueMaxBytes       int64
	Workers             int
	MaxEmailsPerInbox   int
	MaxInboxBytes       int64
	SpoolDir            string
	SpoolRetryInterval  time.Duration
	SpoolMaxAge         time.Duration
	SPFTimeout          time.Duration
	SPFCacheSize        int
	SPFCacheTTL         time.Duration
}

func orInt(v, d int) int {
	if v > 0 {
		return v
	}
	return d
}

func orInt64(v, d int64) int64 {
	if v > 0 {
		return v
	}
	return d
}

func orDur(v, d time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return d
}

// LimitsFromConfig resolves the effective limits.
func LimitsFromConfig(c config.SMTPConfig) Limits {
	l := Limits{
		MaxSize:             orInt64(c.MaxSize, 25*1024*1024),
		MaxConnections:      orInt(c.MaxConnections, 100),
		MaxConnectionsPerIP: orInt(c.MaxConnectionsPerIP, 10),
		IdleTimeout:         orDur(c.IdleTimeout, 5*time.Minute),
		DataTimeout:         orDur(c.DataTimeout, 10*time.Minute),
		SessionTimeout:      orDur(c.SessionTimeout, 30*time.Minute),
		MaxCommands:         orInt(c.MaxCommands, 1000),
		MaxRecipients:       orInt(c.MaxRecipients, 100),
		MaxCommandLine:      orInt(c.MaxCommandLine, 4096),
		MaxDataLine:         orInt(c.MaxDataLine, 4096),
		RejectBareLF:        strings.EqualFold(strings.TrimSpace(c.BareLFPolicy), "reject"),
		MaxMIMEDepth:        orInt(c.MaxMIMEDepth, 10),
		MaxMIMEParts:        orInt(c.MaxMIMEParts, 500),
		ParseTimeout:        orDur(c.ParseTimeout, 10*time.Second),
		ParseWorkers:        orInt(c.ParseWorkers, runtime.NumCPU()),
		QueueSize:           orInt(c.QueueSize, 1000),
		QueueMaxBytes:       orInt64(c.QueueMaxBytes, 256*1024*1024),
		Workers:             orInt(c.Workers, 4),
		MaxEmailsPerInbox:   orInt(c.MaxEmailsPerInbox, 1000),
		MaxInboxBytes:       orInt64(c.MaxInboxBytes, 100*1024*1024),
		SpoolDir:            c.SpoolDir,
		SpoolRetryInterval:  orDur(c.SpoolRetryInterval, time.Minute),
		SpoolMaxAge:         orDur(c.SpoolMaxAge, 72*time.Hour),
		SPFTimeout:          orDur(c.SPFTimeout, 2*time.Second),
		SPFCacheSize:        orInt(c.SPFCacheSize, 10000),
		SPFCacheTTL:         orDur(c.SPFCacheTTL, 10*time.Minute),
	}
	if l.SpoolDir == "" {
		l.SpoolDir = "./data/spool"
	}
	// RFC 5321 minimums: a limit below these would reject valid traffic.
	if l.MaxCommandLine < 512 {
		l.MaxCommandLine = 512
	}
	if l.MaxDataLine < 1000 {
		l.MaxDataLine = 1000
	}
	// The queue must be able to hold at least one maximum-size message.
	if l.QueueMaxBytes < l.MaxSize {
		l.QueueMaxBytes = l.MaxSize
	}
	return l
}
