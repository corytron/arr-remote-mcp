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
	EnvSonarrURL      = "ARR_MCP_SONARR_URL"           // http(s)://host:port[/urlbase]; an app is on when its URL is set, and at least one app is required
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

// AppNames are the apps this build can serve, in the order they are shown
// (multi-app.md §3). An app is on when its URL is set.
var AppNames = []string{"sonarr", "radarr", "prowlarr", "bazarr", "profilarr"}

// AppTitle is an app's name as people write it.
func AppTitle(app string) string {
	if app == "" {
		return ""
	}
	return strings.ToUpper(app[:1]) + app[1:]
}

// The settings of one app: ARR_MCP_<APP>_URL, _API_KEY_FILE and _API_KEY.
func EnvAppURL(app string) string     { return "ARR_MCP_" + strings.ToUpper(app) + "_URL" }
func EnvAppKeyFile(app string) string { return "ARR_MCP_" + strings.ToUpper(app) + "_API_KEY_FILE" }
func EnvAppKey(app string) string     { return "ARR_MCP_" + strings.ToUpper(app) + "_API_KEY" }

// AppConfig is one configured app.
type AppConfig struct {
	Name   string // "sonarr", "radarr"
	URL    string // no trailing slash
	APIKey string
}

// hadLegacyName lists the settings that existed before the rename (D22).
// Only these are still read under SONARR_MCP_: a setting added later never
// had an old name.
var hadLegacyName = map[string]bool{
	EnvListen: true, EnvPublicURL: true, EnvSonarrURL: true, EnvSonarrKeyFile: true, EnvSonarrKey: true,
	EnvDataDir: true, EnvSessionKeyFile: true, EnvClients: true, EnvProxyHeader: true, EnvProxyCIDRs: true,
	EnvLogLevel: true, EnvWrites: true, EnvDelete: true,
}

// LegacyName is the name a setting had before the project was renamed (D22):
// ARR_MCP_X was SONARR_MCP_X. It is "" for a setting that did not exist then.
func LegacyName(name string) string {
	if !hadLegacyName[name] {
		return ""
	}
	return "SONARR_MCP_" + strings.TrimPrefix(name, "ARR_MCP_")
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
			note := ""
			if name == EnvWrites || name == EnvDelete {
				// D27: the switch is for the whole server, so a value set
				// for Sonarr alone now covers every configured app.
				note = " (it applies to every configured app)"
			}
			warn(old + " is the old name of " + name + ": it still works, rename it when convenient" + note)
		}
		return v
	}
}

// Config is the validated configuration.
type Config struct {
	Listen    string
	PublicURL string // https origin, no path: the OAuth issuer
	// Apps are the configured apps, in the order of AppNames. At least one.
	Apps []AppConfig
	// SonarrURL and SonarrAPIKey repeat the Sonarr entry of Apps ("" when
	// Sonarr is not configured).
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

// App returns the configured app of that name.
func (c Config) App(name string) (AppConfig, bool) {
	for _, a := range c.Apps {
		if a.Name == name {
			return a, true
		}
	}
	return AppConfig{}, false
}

// AppList is the names of the configured apps, in order.
func (c Config) AppList() []string {
	out := make([]string, 0, len(c.Apps))
	for _, a := range c.Apps {
		out = append(out, a.Name)
	}
	return out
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
	// The apps (multi-app.md §3): an app is on when its URL is set. For its
	// API key the file wins over the environment value. The value is removed
	// from the process environment once read, so children and
	// /proc/self/environ readers do not see it. It is never logged.
	var envURLs []string
	for _, name := range AppNames {
		envURL, envFile, envKey := EnvAppURL(name), EnvAppKeyFile(name), EnvAppKey(name)
		envURLs = append(envURLs, envURL)
		rawEnvKey := getenv(envKey)
		if rawEnvKey != "" {
			os.Unsetenv(envKey) // also when it is only whitespace
			if old := LegacyName(envKey); old != "" {
				os.Unsetenv(old)
			}
		}
		keyVal := strings.TrimSpace(rawEnvKey)
		a := AppConfig{Name: name, URL: strings.TrimRight(strings.TrimSpace(getenv(envURL)), "/")}
		if a.URL == "" && getenv(envFile) == "" && rawEnvKey == "" {
			continue // this app is off
		}
		if a.URL == "" {
			errs = append(errs, fmt.Errorf("%s is required: %s has an API key but no URL", envURL, AppTitle(name)))
		} else {
			u, err := url.Parse(a.URL)
			switch {
			case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
				errs = append(errs, fmt.Errorf("%s must be an http(s) URL such as http://192.0.2.8:8989, with no query or credentials", envURL))
			case u.Scheme == "http" && !privateHost(u.Hostname()):
				c.Warnings = append(c.Warnings, envURL+" is plain http to a host that is not a private or loopback address: the API key crosses the network unencrypted")
			}
		}
		switch {
		case getenv(envFile) != "":
			if keyVal != "" {
				c.Warnings = append(c.Warnings, envKey+" and "+envFile+" are both set; using the file")
			}
			a.APIKey = strings.TrimSpace(string(secret(envFile, 1, "", 0)))
		case keyVal != "":
			a.APIKey = keyVal
		default:
			errs = append(errs, fmt.Errorf("%s or %s is required", envKey, envFile))
		}
		if (getenv(envFile) != "" || keyVal != "") && !validKey(a.APIKey) {
			where := "Settings > General"
			if name == "profilarr" {
				where = "Settings > Security"
			}
			errs = append(errs, fmt.Errorf("the %s API key is empty or contains spaces or control characters (copy it from %s's %s)", AppTitle(name), AppTitle(name), where))
			a.APIKey = ""
		}
		c.Apps = append(c.Apps, a)
		if name == "sonarr" {
			c.SonarrURL, c.SonarrAPIKey = a.URL, a.APIKey
		}
	}
	if len(c.Apps) == 0 {
		errs = append(errs, fmt.Errorf("no app is configured: set %s, with its API key", strings.Join(envURLs, " or ")))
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
