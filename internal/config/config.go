// Package config reads the server's settings from environment variables and
// flags (design §7). Secrets come from files; the one exception is the
// Sonarr API key, which may also be an environment value. The internal keys
// are generated into the data directory when no file is configured. There are no defaults that name a real host, address or credential.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

// Environment variable names (design §7).
const (
	EnvListen         = "ARR_MCP_LISTEN"               // default :8080
	EnvPublicURL      = "ARR_MCP_PUBLIC_URL"           // required: https origin, e.g. https://arr-mcp.example.net
	EnvSonarrURL      = "ARR_MCP_SONARR_URL"           // required: http(s)://host:port[/urlbase]
	EnvSonarrKeyFile  = "ARR_MCP_SONARR_API_KEY_FILE"  // file holding the API key (or use ARR_MCP_SONARR_API_KEY)
	EnvSonarrKey      = "ARR_MCP_SONARR_API_KEY"       // alternative to the file; the file wins; cleared from the environment after reading
	EnvDataDir        = "ARR_MCP_DATA_DIR"             // default /data
	EnvSessionKeyFile = "ARR_MCP_SESSION_KEY_FILE"     // optional: file, >= 32 bytes; default <data>/session_key, generated
	EnvClients        = "ARR_MCP_CLIENT_IDS"           // optional: extra CIMD client_id URLs, comma separated
	EnvProxyHeader    = "ARR_MCP_TRUSTED_PROXY_HEADER" // optional, e.g. X-Forwarded-For
	EnvProxyCIDRs     = "ARR_MCP_TRUSTED_PROXY_CIDRS"  // required with the header, comma separated
	EnvLogLevel       = "ARR_MCP_LOG_LEVEL"            // debug|info|warn|error, default info
	EnvWrites         = "ARR_MCP_ENABLE_WRITES"        // default true: add_series, run_command, manual_import (D7)
	EnvDelete         = "ARR_MCP_ENABLE_DELETE"        // default false: delete_series (D8)
)

// LegacyName is the name a setting had before the project was renamed (D22):
// ARR_MCP_X was SONARR_MCP_X. It is "" for a name without the prefix.
func LegacyName(name string) string {
	if rest, ok := strings.CutPrefix(name, "ARR_MCP_"); ok {
		return "SONARR_MCP_" + rest
	}
	return ""
}

// withLegacy wraps getenv so that a setting still given under its old name is
// read (multi-app.md §3). The new name wins. Each old name in use is reported
// once through warn, which may be nil.
func withLegacy(getenv func(string) string, warn func(string)) func(string) string {
	seen := map[string]bool{}
	return func(name string) string {
		if v := getenv(name); v != "" {
			return v
		}
		old := LegacyName(name)
		if old == "" {
			return ""
		}
		v := getenv(old)
		if v != "" && warn != nil && !seen[old] {
			seen[old] = true
			warn(old + " is the old name of " + name + ": it still works, rename it when convenient")
		}
		return v
	}
}

// Config is the validated configuration.
type Config struct {
	Listen       string
	PublicURL    string // https origin, no path: the OAuth issuer
	SonarrURL    string // no trailing slash
	SonarrAPIKey string
	DataDir      string
	SessionKey   []byte
	ExtraClients []string
	ProxyHeader  string
	ProxyCIDRs   []netip.Prefix
	LogLevel     string
	// Writes turns on add_series, run_command, manual_import and the
	// sonarr:write scope (D7). On unless the variable is "false".
	Writes bool
	// Delete turns on delete_series and the sonarr:delete scope (D8). Off
	// unless the variable is "true".
	Delete bool

	// DevInsecureOwner allows starting without the passkey authenticator.
	// It only works when Listen is a loopback address.
	DevInsecureOwner bool
	// Healthcheck is set by the "healthcheck" subcommand.
	Healthcheck bool
	// Warnings are non-fatal findings for the caller to log.
	Warnings []string
}

// DataDirFrom returns the data directory per the environment (offline
// admin commands use it without loading the full configuration).
func DataDirFrom(getenv func(string) string) string {
	return orDefault(withLegacy(getenv, nil)(EnvDataDir), "/data")
}

// Issuer is the OAuth issuer (the public origin).
func (c Config) Issuer() string { return c.PublicURL }

// Resource is the exact MCP URL (design §3.1).
func (c Config) Resource() string { return c.PublicURL + "/mcp" }

// Load parses args (without the program name) and getenv. readFile reads
// secret files and stat checks their mode; nil means os.ReadFile and os.Stat.
func Load(args []string, getenv func(string) string, readFile func(string) ([]byte, error), stat func(string) (fs.FileInfo, error)) (Config, error) {
	if readFile == nil {
		readFile = os.ReadFile
	}
	if stat == nil {
		stat = os.Stat
	}
	var c Config
	getenv = withLegacy(getenv, func(w string) { c.Warnings = append(c.Warnings, w) })
	if len(args) > 0 && args[0] == "healthcheck" {
		c.Healthcheck = true
		c.Listen = orDefault(getenv(EnvListen), ":8080")
		return c, nil
	}
	fs := flag.NewFlagSet("arr-remote-mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listen := fs.String("listen", "", "listen address (overrides "+EnvListen+")")
	dev := fs.Bool("dev-insecure-owner", false, "development only: run without the passkey authenticator; loopback only; no DNS-rebinding Host check on the OAuth routes")
	if err := fs.Parse(args); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	c.Listen = orDefault(*listen, orDefault(getenv(EnvListen), ":8080"))
	c.DevInsecureOwner = *dev
	c.DataDir = orDefault(getenv(EnvDataDir), "/data")
	c.ProxyHeader = getenv(EnvProxyHeader)
	c.LogLevel = strings.ToLower(orDefault(getenv(EnvLogLevel), "info"))
	var berr error
	if c.Writes, berr = boolEnv(getenv, EnvWrites, true); berr != nil {
		return c, berr
	}
	if c.Delete, berr = boolEnv(getenv, EnvDelete, false); berr != nil {
		return c, berr
	}

	var errs []error
	req := func(name, v string) {
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", name))
		}
	}
	pub := strings.TrimRight(getenv(EnvPublicURL), "/")
	req(EnvPublicURL, pub)
	if pub != "" {
		u, err := url.Parse(pub)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, fmt.Errorf("%s must be an https origin without a path", EnvPublicURL))
		}
		c.PublicURL = pub
	}
	c.SonarrURL = strings.TrimRight(strings.TrimSpace(getenv(EnvSonarrURL)), "/")
	req(EnvSonarrURL, c.SonarrURL)
	if c.SonarrURL != "" {
		u, err := url.Parse(c.SonarrURL)
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
			errs = append(errs, fmt.Errorf("%s must be an http(s) URL such as http://192.0.2.8:8989, with no query or credentials", EnvSonarrURL))
		case u.Scheme == "http" && !privateHost(u.Hostname()):
			c.Warnings = append(c.Warnings, EnvSonarrURL+" is plain http to a host that is not a private or loopback address: the API key crosses the network unencrypted")
		}
	}
	// secret reads a secret file. With no path configured it generates (or
	// reuses) <data>/<genName> when genName is set, else the value is required.
	secret := func(env string, min int, genName string, genSize int) []byte {
		p := getenv(env)
		if p == "" && genName != "" {
			b, err := LoadOrCreateKey(c.DataDir, genName, genSize, min)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s unset, internal key: %w", env, err))
			}
			return b
		}
		if p == "" {
			errs = append(errs, fmt.Errorf("%s is required", env))
			return nil
		}
		fi, err := stat(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", env, err))
			return nil
		}
		if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 {
			errs = append(errs, fmt.Errorf("%s: %s must be a regular file that is not group- or world-writable", env, p))
			return nil
		}
		if fi.Mode().Perm()&0o004 != 0 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("secret file %s is world-readable", p))
		}
		b, err := readFile(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", env, err))
			return nil
		}
		b = []byte(strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"))
		if len(b) < min {
			errs = append(errs, fmt.Errorf("%s: secret must be at least %d bytes", env, min))
			return nil
		}
		return b
	}
	// The API key: the file wins over the environment value. The value is
	// removed from the process environment once read, so children and
	// /proc/self/environ readers do not see it. It is never logged.
	rawEnvKey := getenv(EnvSonarrKey)
	if rawEnvKey != "" {
		os.Unsetenv(EnvSonarrKey) // also when it is only whitespace
		os.Unsetenv(LegacyName(EnvSonarrKey))
	}
	envKey := strings.TrimSpace(rawEnvKey)
	switch {
	case getenv(EnvSonarrKeyFile) != "":
		if envKey != "" {
			c.Warnings = append(c.Warnings, EnvSonarrKey+" and "+EnvSonarrKeyFile+" are both set; using the file")
		}
		c.SonarrAPIKey = strings.TrimSpace(string(secret(EnvSonarrKeyFile, 1, "", 0)))
	case envKey != "":
		c.SonarrAPIKey = envKey
	default:
		errs = append(errs, fmt.Errorf("%s or %s is required", EnvSonarrKey, EnvSonarrKeyFile))
	}
	if (getenv(EnvSonarrKeyFile) != "" || envKey != "") && !validKey(c.SonarrAPIKey) {
		errs = append(errs, errors.New("the Sonarr API key is empty or contains spaces or control characters (copy it from Sonarr's Settings > General)"))
		c.SonarrAPIKey = ""
	}
	c.SessionKey = secret(EnvSessionKeyFile, 32, "session_key", 48)
	for _, s := range strings.Split(getenv(EnvClients), ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.ExtraClients = append(c.ExtraClients, s)
		}
	}
	for _, s := range strings.Split(getenv(EnvProxyCIDRs), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", EnvProxyCIDRs, err))
			continue
		}
		c.ProxyCIDRs = append(c.ProxyCIDRs, p)
	}
	if c.ProxyHeader != "" && len(c.ProxyCIDRs) == 0 {
		errs = append(errs, fmt.Errorf("%s requires %s", EnvProxyHeader, EnvProxyCIDRs))
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("%s must be debug, info, warn or error", EnvLogLevel))
	}
	if c.DevInsecureOwner && !IsLoopbackAddr(c.Listen) {
		errs = append(errs, errors.New("--dev-insecure-owner only works with a loopback listen address (127.0.0.1 or [::1] with an explicit host)"))
	}
	return c, errors.Join(errs...)
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// IsLoopbackAddr reports whether a listen address names a loopback IP
// explicitly. ":8080" and "0.0.0.0:8080" are not loopback.
func IsLoopbackAddr(addr string) bool {
	h, _, err := splitHostPort(addr)
	if err != nil || h == "" {
		return false
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}

func splitHostPort(addr string) (string, string, error) { return net.SplitHostPort(addr) }

// validKey reports whether k is a non-empty run of printable ASCII with no
// spaces, as Sonarr's keys are (32 hex characters).
func validKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] <= ' ' || k[i] > '~' {
			return false
		}
	}
	return true
}

// boolEnv reads "true" or "false" (any case, surrounding space ignored),
// def when unset.
func boolEnv(getenv func(string) string, name string, def bool) (bool, error) {
	switch v := strings.ToLower(strings.TrimSpace(getenv(name))); v {
	case "":
		return def, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("config: %s must be true or false, got %q", name, v)
	}
}

// privateHost reports whether host is a loopback or private address, or a
// single-label name or .local/.lan/.internal/.home.arpa name, where plain
// http is normal for Sonarr.
func privateHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	h := strings.ToLower(host)
	if h == "localhost" || !strings.Contains(h, ".") {
		return true
	}
	for _, sfx := range []string{".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(h, sfx) {
			return true
		}
	}
	return false
}
