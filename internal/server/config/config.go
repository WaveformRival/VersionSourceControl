// Package config loads and validates the configuration of avcs-server
// (docs/plan/07-security-deploy.md §2).
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/robfig/cron/v3"
)

// FileName is the name of the configuration file that is searched next to the executable.
const FileName = "avcs-server.toml"

// TLS modes.
const (
	TLSSelfSigned = "self-signed"
	TLSFiles      = "files"
	// TLSNone serves plain HTTP; it is for tests only.
	TLSNone = "none"
)

// Log levels.
const (
	LogDebug = "debug"
	LogInfo  = "info"
	LogWarn  = "warn"
	LogError = "error"
)

// Config is the whole configuration. Every key has a default (see Default).
type Config struct {
	Server   Server   `toml:"server"`
	TLS      TLS      `toml:"tls"`
	Storage  Storage  `toml:"storage"`
	Limits   Limits   `toml:"limits"`
	Security Security `toml:"security"`
	GC       GC       `toml:"gc"`
	Backup   Backup   `toml:"backup"`
	Events   Events   `toml:"events"`
	Log      Log      `toml:"log"`
}

// Server is the [server] table.
type Server struct {
	// Listen is the host:port to listen on.
	Listen string `toml:"listen"`
	// PublicURL is the address that users type in.
	PublicURL string `toml:"public_url"`
	// Name is the display name of the server.
	Name string `toml:"name"`
	// MinClientVersion is the lowest client version that the server accepts (X.Y.Z).
	MinClientVersion string `toml:"min_client_version"`
}

// TLS is the [tls] table.
type TLS struct {
	// Mode is self-signed, files or none.
	Mode string `toml:"mode"`
	// CertFile and KeyFile are PEM files for the mode "files".
	CertFile string `toml:"cert_file"`
	KeyFile  string `toml:"key_file"`
	// ExtraSANs are additional names and IPs of the self-signed certificate.
	ExtraSANs []string `toml:"extra_sans"`
}

// Storage is the [storage] table.
type Storage struct {
	DataDir string `toml:"data_dir"`
}

// Limits is the [limits] table.
type Limits struct {
	MaxJSONBodyMB             int `toml:"max_json_body_mb"`
	MaxConcurrentChunkUploads int `toml:"max_concurrent_chunk_uploads"`
}

// Security is the [security] table.
type Security struct {
	TokenTTLDays          int `toml:"token_ttl_days"`
	LoginMaxFailures      int `toml:"login_max_failures"`
	LoginLockoutMinutes   int `toml:"login_lockout_minutes"`
	LoginMaxFailuresPerIP int `toml:"login_max_failures_per_ip"`
}

// GC is the [gc] table.
type GC struct {
	// Schedule is a five-field cron expression; "" switches the schedule off.
	Schedule string `toml:"schedule"`
}

// Backup is the [backup] table.
type Backup struct {
	// Dest is the directory of the backups; "" switches backups off.
	Dest string `toml:"dest"`
	// Schedule is a five-field cron expression; "" means no schedule.
	Schedule string `toml:"schedule"`
	// Keep is the number of database snapshots to keep.
	Keep int `toml:"keep"`
}

// Events is the [events] table.
type Events struct {
	RetentionDays int `toml:"retention_days"`
}

// Log is the [log] table.
type Log struct {
	Level string `toml:"level"`
}

// Default returns the configuration with the default values of 07 §2.
func Default() Config {
	return Config{
		Server: Server{
			Listen:           "0.0.0.0:7443",
			PublicURL:        "https://vcs.studio.local:7443",
			Name:             "Studio VCS",
			MinClientVersion: "1.0.0",
		},
		TLS:     TLS{Mode: TLSSelfSigned, ExtraSANs: []string{}},
		Storage: Storage{DataDir: "C:/AVCSData"},
		Limits:  Limits{MaxJSONBodyMB: 64, MaxConcurrentChunkUploads: 64},
		Security: Security{
			TokenTTLDays:          90,
			LoginMaxFailures:      5,
			LoginLockoutMinutes:   15,
			LoginMaxFailuresPerIP: 20,
		},
		GC:     GC{Schedule: "0 3 * * 0"},
		Backup: Backup{Keep: 14},
		Events: Events{RetentionDays: 7},
		Log:    Log{Level: LogInfo},
	}
}

// TokenTTL returns the lifetime of a token.
func (c *Config) TokenTTL() time.Duration {
	return time.Duration(c.Security.TokenTTLDays) * 24 * time.Hour
}

// LoginLockout returns how long a login or an IP stays locked after too many failures.
func (c *Config) LoginLockout() time.Duration {
	return time.Duration(c.Security.LoginLockoutMinutes) * time.Minute
}

// EventRetention returns how long events are kept.
func (c *Config) EventRetention() time.Duration {
	return time.Duration(c.Events.RetentionDays) * 24 * time.Hour
}

// MaxJSONBodyBytes returns the limit of a JSON request body in bytes.
func (c *Config) MaxJSONBodyBytes() int64 {
	return int64(c.Limits.MaxJSONBodyMB) << 20
}

// ParseSchedule parses a five-field cron expression (minute hour day month
// weekday). An empty expression gives a nil schedule and no error.
func ParseSchedule(expr string) (cron.Schedule, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, nil
	}
	return cron.ParseStandard(expr)
}

// Problem is one error of the configuration. Key is the dotted name of the
// key (for example "server.listen"); it is empty for a syntax error.
type Problem struct {
	Key     string
	Message string
}

// Error is the error of Load and Parse: every problem found, so that an
// administrator can fix them in one go. The text is Russian.
type Error struct {
	// Path is the file that was read; empty for Parse.
	Path     string
	Problems []Problem
}

// Error implements error.
func (e *Error) Error() string {
	var b strings.Builder
	if e.Path != "" {
		fmt.Fprintf(&b, "ошибка в конфигурации %s:", e.Path)
	} else {
		b.WriteString("ошибка в конфигурации:")
	}
	for _, p := range e.Problems {
		b.WriteString("\n  - ")
		if p.Key != "" {
			fmt.Fprintf(&b, "ключ %q: ", p.Key)
		}
		b.WriteString(p.Message)
	}
	return b.String()
}

// HasKey reports whether there is a problem with the given key.
func (e *Error) HasKey(key string) bool {
	for _, p := range e.Problems {
		if p.Key == key {
			return true
		}
	}
	return false
}

// DefaultPath returns the default location of the file: next to the executable.
func DefaultPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the executable: %w", err)
	}
	return filepath.Join(filepath.Dir(exe), FileName), nil
}

// Load reads and validates the file. Relative paths of the file (data_dir,
// cert_file, key_file, backup.dest) are resolved against the directory of
// the configuration file, because a service does not start in a known folder.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the path is the --config argument of the administrator
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("файл конфигурации не найден: %s (укажите путь флагом --config)", path)
		}
		return Config{}, fmt.Errorf("чтение конфигурации %s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Config{}, fmt.Errorf("путь к конфигурации %s: %w", path, err)
	}
	cfg, err := parse(raw, filepath.Dir(abs))
	var ce *Error
	if errors.As(err, &ce) {
		ce.Path = path
	}
	return cfg, err
}

// Parse decodes and validates TOML text. Relative paths are kept as they are.
func Parse(data []byte) (Config, error) {
	return parse(data, "")
}

func parse(data []byte, baseDir string) (Config, error) {
	cfg := Default()
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return Config{}, &Error{Problems: []Problem{decodeProblem(err)}}
	}

	var problems []Problem
	for _, k := range md.Undecoded() {
		problems = append(problems, Problem{Key: k.String(), Message: "неизвестный ключ"})
	}
	if len(problems) > 0 {
		return Config{}, &Error{Problems: problems}
	}

	if baseDir != "" {
		cfg.resolvePaths(baseDir)
	}
	if problems := cfg.validate(); len(problems) > 0 {
		return Config{}, &Error{Problems: problems}
	}
	return cfg, nil
}

// Validate checks the values and returns every problem as an *Error, or nil.
func (c *Config) Validate() error {
	if problems := c.validate(); len(problems) > 0 {
		return &Error{Problems: problems}
	}
	return nil
}

var typeMismatch = regexp.MustCompile(`line (\d+) \(last key "([^"]+)"\): incompatible types: TOML value has type ([^;]+); destination has type (.+)$`)

var typeNames = map[string]string{
	"string": "строка", "int64": "целое число", "integer": "целое число", "float64": "дробное число",
	"float": "дробное число", "bool": "логическое значение", "boolean": "логическое значение",
	"[]interface {}": "массив", "array": "массив", "map[string]interface {}": "таблица", "table": "таблица",
}

func russianType(t string) string {
	t = strings.TrimSpace(t)
	if n, ok := typeNames[t]; ok {
		return n
	}
	return t
}

// decodeProblem turns an error of the TOML decoder into a problem that names the key.
func decodeProblem(err error) Problem {
	var pe toml.ParseError
	if errors.As(err, &pe) {
		// LastKey of the decoder is the last key that it parsed, which is not
		// always the key with the error, and the line can be the one after an
		// unterminated line. So the key is not named and the line is "near".
		return Problem{Message: fmt.Sprintf("синтаксическая ошибка около строки %d: %s", pe.Position.Line, pe.Message)}
	}
	if m := typeMismatch.FindStringSubmatch(err.Error()); m != nil {
		return Problem{
			Key: m[2],
			Message: fmt.Sprintf("строка %s: неверный тип значения: задано %s, нужно %s",
				m[1], russianType(m[3]), russianType(m[4])),
		}
	}
	return Problem{Message: err.Error()}
}

func (c *Config) resolvePaths(base string) {
	resolve := func(p string) string {
		if p == "" || IsAbsolute(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	c.Storage.DataDir = resolve(c.Storage.DataDir)
	c.TLS.CertFile = resolve(c.TLS.CertFile)
	c.TLS.KeyFile = resolve(c.TLS.KeyFile)
	c.Backup.Dest = resolve(c.Backup.Dest)
}

// IsAbsolute reports whether p is absolute in the Windows or the Unix sense,
// so that the same file is valid on both systems.
func IsAbsolute(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\') &&
		(p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z')
}

var semver = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)

func (c *Config) validate() []Problem {
	var ps []Problem
	add := func(key, format string, args ...any) {
		ps = append(ps, Problem{Key: key, Message: fmt.Sprintf(format, args...)})
	}
	atLeast := func(key string, v, lowest int) {
		if v < lowest {
			add(key, "значение %d меньше допустимого минимума %d", v, lowest)
		}
	}
	atMost := func(key string, v, highest int) {
		if v > highest {
			add(key, "значение %d больше допустимого максимума %d", v, highest)
		}
	}

	// [server]
	if host, port, err := net.SplitHostPort(c.Server.Listen); err != nil {
		add("server.listen", "ожидается адрес вида host:port, например 0.0.0.0:7443")
	} else if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		add("server.listen", "порт %q должен быть числом от 1 до 65535", port)
	} else if strings.ContainsAny(host, " /") {
		add("server.listen", "недопустимое имя хоста %q", host)
	}
	if strings.TrimSpace(c.Server.Name) == "" {
		add("server.name", "имя не может быть пустым")
	}
	if !semver.MatchString(c.Server.MinClientVersion) {
		add("server.min_client_version", "ожидается версия вида X.Y.Z, получено %q", c.Server.MinClientVersion)
	}

	// [tls]
	switch c.TLS.Mode {
	case TLSSelfSigned, TLSFiles, TLSNone:
	default:
		add("tls.mode", "допустимы значения %q, %q и %q, получено %q", TLSSelfSigned, TLSFiles, TLSNone, c.TLS.Mode)
	}
	if c.TLS.Mode == TLSFiles {
		if c.TLS.CertFile == "" {
			add("tls.cert_file", "для tls.mode = %q нужно указать файл сертификата", TLSFiles)
		}
		if c.TLS.KeyFile == "" {
			add("tls.key_file", "для tls.mode = %q нужно указать файл ключа", TLSFiles)
		}
	}
	for i, san := range c.TLS.ExtraSANs {
		if strings.TrimSpace(san) == "" || strings.ContainsAny(san, " /") {
			add("tls.extra_sans", "элемент %d (%q) не является именем хоста или IP-адресом", i+1, san)
		}
	}

	// [server].public_url depends on the TLS mode.
	validatePublicURL(c, add)

	// [storage]
	if c.Storage.DataDir == "" {
		add("storage.data_dir", "каталог данных не может быть пустым")
	} else if !IsAbsolute(c.Storage.DataDir) {
		add("storage.data_dir", "нужен абсолютный путь, получено %q", c.Storage.DataDir)
	}

	// [limits]
	atLeast("limits.max_json_body_mb", c.Limits.MaxJSONBodyMB, 1)
	atMost("limits.max_json_body_mb", c.Limits.MaxJSONBodyMB, 1024)
	atLeast("limits.max_concurrent_chunk_uploads", c.Limits.MaxConcurrentChunkUploads, 1)
	atMost("limits.max_concurrent_chunk_uploads", c.Limits.MaxConcurrentChunkUploads, 1024)

	// [security]
	atLeast("security.token_ttl_days", c.Security.TokenTTLDays, 1)
	atMost("security.token_ttl_days", c.Security.TokenTTLDays, 3650)
	atLeast("security.login_max_failures", c.Security.LoginMaxFailures, 1)
	atLeast("security.login_lockout_minutes", c.Security.LoginLockoutMinutes, 1)
	atLeast("security.login_max_failures_per_ip", c.Security.LoginMaxFailuresPerIP, 1)

	// [gc], [backup]
	if _, err := ParseSchedule(c.GC.Schedule); err != nil {
		add("gc.schedule", "некорректное расписание cron (минута час день месяц день_недели): %v", err)
	}
	if _, err := ParseSchedule(c.Backup.Schedule); err != nil {
		add("backup.schedule", "некорректное расписание cron (минута час день месяц день_недели): %v", err)
	}
	if c.Backup.Dest != "" && !IsAbsolute(c.Backup.Dest) {
		add("backup.dest", "нужен абсолютный путь, получено %q", c.Backup.Dest)
	}
	if strings.TrimSpace(c.Backup.Schedule) != "" && c.Backup.Dest == "" {
		add("backup.schedule", "расписание задано, а каталог backup.dest пуст")
	}
	atLeast("backup.keep", c.Backup.Keep, 1)

	// [events], [log]
	atLeast("events.retention_days", c.Events.RetentionDays, 1)
	switch c.Log.Level {
	case LogDebug, LogInfo, LogWarn, LogError:
	default:
		add("log.level", "допустимы значения %q, %q, %q и %q, получено %q", LogDebug, LogInfo, LogWarn, LogError, c.Log.Level)
	}
	return ps
}

func validatePublicURL(c *Config, add func(key, format string, args ...any)) {
	const key = "server.public_url"
	u, err := url.Parse(c.Server.PublicURL)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		add(key, "ожидается адрес вида https://host:7443, получено %q", c.Server.PublicURL)
		return
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && c.TLS.Mode == TLSNone:
		// Plain HTTP is only for tests.
	case c.TLS.Mode == TLSNone:
		add(key, "нужна схема http:// или https://, получено %q", c.Server.PublicURL)
	default:
		add(key, "при tls.mode = %q нужна схема https://, получено %q", c.TLS.Mode, c.Server.PublicURL)
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		add(key, "адрес не должен содержать путь, параметры и имя пользователя: %q", c.Server.PublicURL)
	}
}
