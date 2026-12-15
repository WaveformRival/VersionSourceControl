package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/internal/server/setup"
)

// env gives the dependencies of the offline commands.
func (a *app) env() setup.Env {
	var clk clock.Clock = clock.Real{}
	if a.clock != nil {
		clk = a.clock
	}
	return setup.Env{
		Clock:    clk,
		Logger:   slog.New(slog.NewTextHandler(a.stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
		Hostname: a.hostname,
	}
}

// initServer is the command init (07 §3): it creates the data directory, the
// database, the certificate and the first administrator, and tells the operator
// what they need to know: the password (only when it was generated) and the
// fingerprint of the certificate.
func (a *app) initServer(inv *invocation, cfg *config.Config) error {
	res, err := setup.Init(context.Background(), cfg, setup.InitOptions{
		AdminLogin: inv.AdminLogin, AdminPassword: inv.AdminPassword,
	}, a.env())
	if err != nil {
		return err
	}

	var b strings.Builder
	b.WriteString("Сервер инициализирован.\n")
	fmt.Fprintf(&b, "Каталог данных:       %s\n", cfg.Storage.DataDir)
	fmt.Fprintf(&b, "База данных:          %s\n", res.DBPath)
	fmt.Fprintf(&b, "Идентификатор сервера: %s\n", res.ServerID)
	fmt.Fprintf(&b, "Администратор:        %s\n", inv.AdminLogin)
	if res.AdminPassword != "" {
		fmt.Fprintf(&b, "Пароль:               %s\n", res.AdminPassword)
		b.WriteString("Пароль временный и показан один раз: при первом входе его нужно сменить.\n")
	}
	if res.Fingerprint != "" {
		fmt.Fprintf(&b, "Отпечаток SHA-256:    %s\n", res.Fingerprint)
		b.WriteString("Сообщите отпечаток пользователям: они сверяют его при первом подключении.\n")
	} else {
		b.WriteString("TLS выключен (tls.mode = \"none\"): используйте только для тестов.\n")
	}
	fmt.Fprintf(&b, "Адрес для пользователей: %s\n", cfg.Server.PublicURL)
	_, err = fmt.Fprint(a.stdout, b.String())
	return err
}

// resetPassword is the command reset-password (07 §3).
func (a *app) resetPassword(inv *invocation, cfg *config.Config) error {
	password, err := setup.ResetPassword(context.Background(), cfg, inv.Login, a.env())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.stdout,
		"Новый пароль пользователя %s: %s\n"+
			"Пароль временный и показан один раз: при следующем входе его нужно сменить. Все токены пользователя отозваны.\n",
		inv.Login, password)
	return err
}
