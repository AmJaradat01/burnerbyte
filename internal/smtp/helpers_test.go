package smtp

import "github.com/amjaradat01/burnerbyte/internal/config"

func configForTest() config.SMTPConfig {
	return config.SMTPConfig{Hostname: "mx.test"}
}
