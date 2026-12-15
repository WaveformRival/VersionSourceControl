package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"avcs/internal/server/config"
)

// Command names (07 §3).
const (
	cmdRun           = "run"
	cmdInit          = "init"
	cmdInstall       = "install"
	cmdUninstall     = "uninstall"
	cmdStart         = "start"
	cmdStop          = "stop"
	cmdBackup        = "backup"
	cmdFsck          = "fsck"
	cmdGC            = "gc"
	cmdCertInfo      = "cert-info"
	cmdResetPassword = "reset-password"
	cmdVersion       = "version"
	cmdHelp          = "help"
)

// Limits of a password (07 §1.2).
const (
	minPasswordLen = 8
	maxPasswordLen = 128
)

// spec describes a command. It is read-only data.
type spec struct {
	name string
	// help is the line of the usage text.
	help string
	// usesConfig is true for the commands that read avcs-server.toml.
	usesConfig bool
	// flags registers the flags of the command in an invocation.
	flags func(fs *flag.FlagSet, inv *invocation)
	// check validates the parsed flags.
	check func(inv *invocation) error
}

func configFlag(fs *flag.FlagSet, inv *invocation) {
	fs.StringVar(&inv.ConfigPath, "config", "", "путь к avcs-server.toml")
}

var commands = []spec{
	{
		name: cmdRun, help: "run [--config <файл>]                 запустить сервер в консоли",
		usesConfig: true, flags: configFlag,
	},
	{
		name:       cmdInit,
		help:       "init --admin-login <логин> [--admin-password <пароль>] [--config <файл>]\n                                       создать каталог данных, БД, TLS и администратора",
		usesConfig: true,
		flags: func(fs *flag.FlagSet, inv *invocation) {
			configFlag(fs, inv)
			fs.StringVar(&inv.AdminLogin, "admin-login", "", "логин администратора")
			fs.StringVar(&inv.AdminPassword, "admin-password", "", "пароль администратора (по умолчанию генерируется)")
		},
		check: func(inv *invocation) error {
			if inv.AdminLogin == "" {
				return errors.New("не задан флаг --admin-login")
			}
			if inv.AdminPassword != "" {
				if n := utf8.RuneCountInString(inv.AdminPassword); n < minPasswordLen || n > maxPasswordLen {
					return fmt.Errorf("пароль должен быть от %d до %d символов", minPasswordLen, maxPasswordLen)
				}
			}
			return nil
		},
	},
	{
		name: cmdInstall, help: "install --config <абсолютный путь>      установить службу",
		usesConfig: true, flags: configFlag,
		check: func(inv *invocation) error {
			if inv.ConfigPath == "" {
				return errors.New("не задан флаг --config: для службы нужен абсолютный путь к файлу конфигурации")
			}
			if !config.IsAbsolute(inv.ConfigPath) {
				return fmt.Errorf("путь к конфигурации должен быть абсолютным: %q", inv.ConfigPath)
			}
			return nil
		},
	},
	{name: cmdUninstall, help: "uninstall                             удалить службу"},
	{name: cmdStart, help: "start                                 запустить службу"},
	{name: cmdStop, help: "stop                                  остановить службу"},
	{
		name: cmdBackup, help: "backup [--dest <каталог>] [--config <файл>]\n                                       резервная копия",
		usesConfig: true,
		flags: func(fs *flag.FlagSet, inv *invocation) {
			configFlag(fs, inv)
			fs.StringVar(&inv.Dest, "dest", "", "каталог резервных копий (по умолчанию backup.dest)")
		},
	},
	{
		name: cmdFsck, help: "fsck [--deep] [--fix] [--config <файл>]  проверка целостности",
		usesConfig: true,
		flags: func(fs *flag.FlagSet, inv *invocation) {
			configFlag(fs, inv)
			fs.BoolVar(&inv.Deep, "deep", false, "перечитать и проверить содержимое чанков")
			fs.BoolVar(&inv.Fix, "fix", false, "исправить найденное, что можно исправить")
		},
	},
	{name: cmdGC, help: "gc [--config <файл>]                  сборка мусора", usesConfig: true, flags: configFlag},
	{name: cmdCertInfo, help: "cert-info [--config <файл>]           отпечаток, SAN и срок действия сертификата", usesConfig: true, flags: configFlag},
	{
		name: cmdResetPassword, help: "reset-password --login <логин> [--config <файл>]\n                                       новый случайный пароль пользователя",
		usesConfig: true,
		flags: func(fs *flag.FlagSet, inv *invocation) {
			configFlag(fs, inv)
			fs.StringVar(&inv.Login, "login", "", "логин пользователя")
		},
		check: func(inv *invocation) error {
			if inv.Login == "" {
				return errors.New("не задан флаг --login")
			}
			return nil
		},
	},
	{name: cmdVersion, help: "version                               версия"},
}

// invocation is a parsed command line.
type invocation struct {
	Command    string
	ConfigPath string // --config; "" selects the file next to the executable

	AdminLogin    string // init
	AdminPassword string // init; never printed or logged
	Dest          string // backup
	Deep, Fix     bool   // fsck
	Login         string // reset-password
}

// usageError is a mistake in the command line.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// parseArgs parses the command line. The help command and the flags -h and
// --help give an invocation with Command "help".
func parseArgs(args []string) (*invocation, error) {
	if len(args) == 0 {
		return nil, usagef("не указана команда")
	}
	name := args[0]
	switch name {
	case cmdHelp, "-h", "--help":
		return &invocation{Command: cmdHelp}, nil
	case "--version", "-version":
		name = cmdVersion
	}

	var sp *spec
	for i := range commands {
		if commands[i].name == name {
			sp = &commands[i]
			break
		}
	}
	if sp == nil {
		return nil, usagef("неизвестная команда %q", name)
	}

	inv := &invocation{Command: sp.name}
	fs := flag.NewFlagSet(sp.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // the errors are reported in Russian below
	if sp.flags != nil {
		sp.flags(fs, inv)
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return &invocation{Command: cmdHelp}, nil
		}
		return nil, usagef("%s", flagError(err))
	}
	if fs.NArg() > 0 {
		return nil, usagef("лишние аргументы: %s", strings.Join(fs.Args(), " "))
	}
	if sp.check != nil {
		if err := sp.check(inv); err != nil {
			return nil, usagef("%v", err)
		}
	}
	return inv, nil
}

// flagError translates the messages of the flag package.
func flagError(err error) string {
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		return "неизвестный флаг " + strings.TrimPrefix(msg, "flag provided but not defined: ")
	case strings.HasPrefix(msg, "flag needs an argument: "):
		return "у флага нет значения: " + strings.TrimPrefix(msg, "flag needs an argument: ")
	default:
		return "неверное значение флага: " + msg
	}
}

// usageText is the help of the program.
func usageText() string {
	var b strings.Builder
	b.WriteString("Использование: avcs-server <команда> [флаги]\n\nКоманды:\n")
	for _, c := range commands {
		b.WriteString("  " + c.help + "\n")
	}
	b.WriteString("\nФайл конфигурации по умолчанию ищется рядом с avcs-server (avcs-server.toml).\n")
	return b.String()
}
