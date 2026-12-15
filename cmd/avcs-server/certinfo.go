package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"avcs/internal/server/config"
	"avcs/internal/server/tlsutil"
)

// certInfo prints the fingerprint, names and validity of the certificate (07 §3).
func (a *app) certInfo(cfg *config.Config) error {
	info, err := tlsutil.Inspect(cfg)
	switch {
	case errors.Is(err, tlsutil.ErrDisabled):
		return errors.New("TLS выключен (tls.mode = \"none\"), сертификата нет")
	case errors.Is(err, tlsutil.ErrNotFound):
		if cfg.TLS.Mode == config.TLSSelfSigned {
			return fmt.Errorf("сертификат не найден (%w); он создаётся командой init", err)
		}
		return fmt.Errorf("сертификат не найден: %w", err)
	case err != nil:
		return err
	}

	const layout = "2006-01-02 15:04:05"
	names := append([]string{}, info.DNSNames...)
	names = append(names, info.IPs...)

	var b strings.Builder
	fmt.Fprintf(&b, "Отпечаток SHA-256: %s\n", info.Fingerprint)
	fmt.Fprintf(&b, "Субъект:           %s\n", info.Subject)
	fmt.Fprintf(&b, "Имена (SAN):       %s\n", strings.Join(names, ", "))
	fmt.Fprintf(&b, "Действует с:       %s UTC\n", info.NotBefore.Format(layout))
	fmt.Fprintf(&b, "Действует по:      %s UTC\n", info.NotAfter.Format(layout))
	fmt.Fprintf(&b, "Файл:              %s\n", info.Path)
	now := a.now()
	switch {
	case now.After(info.NotAfter):
		b.WriteString("Внимание: срок действия сертификата истёк.\n")
	case now.Before(info.NotBefore):
		b.WriteString("Внимание: срок действия сертификата ещё не наступил.\n")
	case info.NotAfter.Sub(now) < 30*24*time.Hour:
		b.WriteString("Внимание: сертификат истекает меньше чем через 30 дней.\n")
	}
	_, err = fmt.Fprint(a.stdout, b.String())
	return err
}
