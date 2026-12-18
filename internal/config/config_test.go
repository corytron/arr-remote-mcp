package config

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func files(m map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if v, ok := m[p]; ok {
			return []byte(v + "\n"), nil
		}
		return nil, errors.New("no such file")
	}
}

type info struct{ mode fs.FileMode }

func (i info) Name() string       { return "f" }
func (i info) Size() int64        { return 1 }
func (i info) Mode() fs.FileMode  { return i.mode }
func (i info) ModTime() time.Time { return time.Time{} }
func (i info) IsDir() bool        { return i.mode.IsDir() }
func (i info) Sys() any           { return nil }

func statMode(m fs.FileMode) func(string) (fs.FileInfo, error) {
	return func(string) (fs.FileInfo, error) { return info{m}, nil }
}

var stat600 = statMode(0o600)

func base() map[string]string {
	return map[string]string{
		EnvPublicURL: "https://arr-mcp.example.net/", EnvSonarrURL: "http://sonarr:8989/",
		EnvSonarrKeyFile: "/k/api", EnvSessionKeyFile: "/k/session",
	}
}

var secrets = map[string]string{"/k/api": "1-key", "/k/session": strings.Repeat("s", 32)}

func TestLoadDefaultsAndDerived(t *testing.T) {
	c, err := Load(nil, env(base()), files(secrets), stat600)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" || !c.Writes || c.Delete || c.DataDir != "/data" || c.LogLevel != "info" || len(c.Warnings) != 0 {
		t.Errorf("defaults: %+v", c)
	}
	if c.Issuer() != "https://arr-mcp.example.net" || c.Resource() != "https://arr-mcp.example.net/mcp" {
		t.Errorf("issuer/resource: %s %s", c.Issuer(), c.Resource())
	}
	if c.SonarrURL != "http://sonarr:8989" {
		t.Errorf("sonarr url: %q", c.SonarrURL)
	}
	if c.SonarrAPIKey != "1-key" {
		t.Errorf("key not trimmed: %q", c.SonarrAPIKey)
	}
}

func TestLoadFeatureFlags(t *testing.T) {
	for _, tc := range []struct {
		writes, del  string
		wantW, wantD bool
	}{
		{"", "", true, false}, {"false", "", false, false}, {"TRUE", "true", true, true}, {" false ", " true ", false, true},
	} {
		m := base()
		m[EnvWrites], m[EnvDelete] = tc.writes, tc.del
		c, err := Load(nil, env(m), files(secrets), stat600)
		if err != nil || c.Writes != tc.wantW || c.Delete != tc.wantD {
			t.Errorf("%q/%q: writes=%v delete=%v err=%v", tc.writes, tc.del, c.Writes, c.Delete, err)
		}
	}
}

func TestSonarrURLWarnings(t *testing.T) {
	for u, warn := range map[string]bool{
		"http://192.0.2.8:8989": true, "http://[fd00::8]:8989": false, "http://127.0.0.1:8989": false, "http://sonarr:8989": false,
		"http://nas.local:8989/sonarr": false, "https://sonarr.example.net": false, "http://sonarr.example.net": true,
	} {
		m := base()
		m[EnvSonarrURL] = u
		c, err := Load(nil, env(m), files(secrets), stat600)
		if err != nil || (len(c.Warnings) > 0) != warn {
			t.Errorf("%s: warnings=%v err=%v", u, c.Warnings, err)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]func(map[string]string){
		"missing public url": func(m map[string]string) { delete(m, EnvPublicURL) },
		"http public url":    func(m map[string]string) { m[EnvPublicURL] = "http://arr-mcp.example.net" },
		"path in public url": func(m map[string]string) { m[EnvPublicURL] = "https://arr-mcp.example.net/x" },
		"bad writes":         func(m map[string]string) { m[EnvWrites] = "yes" },
		"bad delete":         func(m map[string]string) { m[EnvDelete] = "1" },
		"missing sonarr url": func(m map[string]string) { delete(m, EnvSonarrURL) },
		"ftp sonarr url":     func(m map[string]string) { m[EnvSonarrURL] = "ftp://192.0.2.8" },
		"creds in url":       func(m map[string]string) { m[EnvSonarrURL] = "http://u:p@192.0.2.8:8989" },
		"query in url":       func(m map[string]string) { m[EnvSonarrURL] = "http://192.0.2.8:8989/?apikey=x" },
		"no api key":         func(m map[string]string) { delete(m, EnvSonarrKeyFile) },
		"blank key file":     func(m map[string]string) { m[EnvSonarrKeyFile] = "/k/blank" },
		"control in key":     func(m map[string]string) { m[EnvSonarrKeyFile] = "/k/ctl" },
		"missing key file":   func(m map[string]string) { m[EnvSonarrKeyFile] = "/nope" },
		"short session key":  func(m map[string]string) { m[EnvSessionKeyFile] = "/k/short" },
		"header w/o cidrs":   func(m map[string]string) { m[EnvProxyHeader] = "X-Forwarded-For" },
		"bad cidr":           func(m map[string]string) { m[EnvProxyCIDRs] = "nonsense" },
		"bad log level":      func(m map[string]string) { m[EnvLogLevel] = "loud" },
	}
	for name, mod := range cases {
		m := base()
		mod(m)
		f := map[string]string{"/k/short": "abc", "/k/blank": "   ", "/k/ctl": "ab\x01cd"}
		for k, v := range secrets {
			f[k] = v
		}
		if _, err := Load(nil, env(m), files(f), stat600); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDevInsecureOwnerLoopbackOnly(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:8080": true, "[::1]:8080": true, ":8080": false, "0.0.0.0:8080": false, "192.0.2.8:8080": false, "localhost:8080": false} {
		_, err := Load([]string{"--dev-insecure-owner", "--listen", addr}, env(base()), files(secrets), stat600)
		if (err == nil) != ok {
			t.Errorf("%s: err=%v, want ok=%v", addr, err, ok)
		}
	}
}

func TestHealthcheckNeedsNoConfig(t *testing.T) {
	c, err := Load([]string{"healthcheck"}, env(map[string]string{EnvListen: ":9000"}), nil, nil)
	if err != nil || !c.Healthcheck || c.Listen != ":9000" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestSecretsNeverInErrors(t *testing.T) {
	_, err := Load(nil, env(base()), files(map[string]string{"/k/api": "1-key", "/k/session": "short"}), stat600)
	if err == nil || strings.Contains(err.Error(), "short") && !strings.Contains(err.Error(), "at least") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "1-key") {
		t.Fatalf("API key in error: %v", err)
	}
}

func TestSecretFileModes(t *testing.T) {
	for name, c := range map[string]struct {
		mode fs.FileMode
		ok   bool
		warn bool
	}{
		"0600": {0o600, true, false}, "0440 root-owned": {0o440, true, false}, "0444": {0o444, true, true},
		"group-writable": {0o660, false, false}, "world-writable": {0o602, false, false},
		"directory": {fs.ModeDir | 0o700, false, false}, "symlink-ish": {fs.ModeSymlink | 0o600, false, false},
	} {
		cfg, err := Load(nil, env(base()), files(secrets), statMode(c.mode))
		if (err == nil) != c.ok || (len(cfg.Warnings) > 0) != c.warn {
			t.Errorf("%s: err=%v warnings=%v", name, err, cfg.Warnings)
		}
	}
}

// withData returns an env with no session key file and the data dir set.
func withData(t *testing.T) (map[string]string, string) {
	t.Helper()
	dir := t.TempDir()
	m := base()
	delete(m, EnvSessionKeyFile)
	m[EnvDataDir] = dir
	return m, dir
}

func TestInternalKeyGeneratedThenReused(t *testing.T) {
	m, dir := withData(t)
	c1, err := Load(nil, env(m), files(secrets), stat600)
	if err != nil {
		t.Fatal(err)
	}
	if len(c1.SessionKey) != 48 {
		t.Fatalf("size %d", len(c1.SessionKey))
	}
	fi, err := os.Stat(filepath.Join(dir, "session_key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("session_key: %v %v", fi, err)
	}
	if es, _ := filepath.Glob(filepath.Join(dir, ".*.tmp*")); len(es) != 0 {
		t.Fatalf("temp files left: %v", es)
	}
	c2, err := Load(nil, env(m), files(secrets), stat600)
	if err != nil || string(c2.SessionKey) != string(c1.SessionKey) {
		t.Fatalf("second run did not reuse: %v", err)
	}
}

func TestInternalKeyBadFileRefused(t *testing.T) {
	m, dir := withData(t)
	p := filepath.Join(dir, "session_key")
	if err := os.WriteFile(p, []byte(strings.Repeat("k", 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, 0o666) // WriteFile is subject to umask
	if _, err := Load(nil, env(m), files(secrets), stat600); err == nil || !strings.Contains(err.Error(), "world-writable") {
		t.Fatalf("world-writable accepted: %v", err)
	}
	os.Chmod(p, 0o600)
	os.WriteFile(p, []byte("short"), 0o600)
	if _, err := Load(nil, env(m), files(secrets), stat600); err == nil || !strings.Contains(err.Error(), "shorter") {
		t.Fatalf("short key accepted: %v", err)
	}
}

func TestInternalKeyOwnerMismatchRefused(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOrCreateKey(dir, "k", 32, 16); err != nil {
		t.Fatal(err)
	}
	old := getuid
	getuid = func() int { return os.Getuid() + 1 }
	defer func() { getuid = old }()
	if _, err := LoadOrCreateKey(dir, "k", 32, 16); err == nil || !strings.Contains(err.Error(), "owned by") {
		t.Fatalf("owner mismatch accepted: %v", err)
	}
}

func TestInternalKeyGroupReadableWarnedNotRefused(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k")
	os.WriteFile(p, []byte(strings.Repeat("k", 32)), 0o600)
	os.Chmod(p, 0o640)
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	for range 2 {
		if b, err := LoadOrCreateKey(dir, "k", 32, 16); err != nil || len(b) != 32 {
			t.Fatalf("group-readable refused: %v", err)
		}
	}
	if n := strings.Count(buf.String(), "level=WARN"); n != 1 || !strings.Contains(buf.String(), p) || !strings.Contains(buf.String(), "0640") {
		t.Fatalf("want one warning naming path and mode, got %q", buf.String())
	}
}

func TestExplicitKeyFileWins(t *testing.T) {
	m, dir := withData(t)
	m[EnvSessionKeyFile] = "/k/session"
	c, err := Load(nil, env(m), files(secrets), stat600)
	if err != nil || string(c.SessionKey) != secrets["/k/session"] {
		t.Fatalf("%v", err)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("generated keys despite explicit files: %v", es)
	}
}

func TestSonarrKeyPrecedenceAndEnvCleared(t *testing.T) {
	m := base()
	delete(m, EnvSonarrKeyFile)
	m[EnvSonarrKey] = "env-key"
	t.Setenv(EnvSonarrKey, "env-key")
	c, err := Load(nil, env(m), files(secrets), stat600)
	if err != nil || c.SonarrAPIKey != "env-key" || len(c.Warnings) != 0 {
		t.Fatalf("env only: %q %v %v", c.SonarrAPIKey, c.Warnings, err)
	}
	if _, ok := os.LookupEnv(EnvSonarrKey); ok {
		t.Error("API key still in the process environment")
	}
	m[EnvSonarrKeyFile] = "/k/api"
	c, err = Load(nil, env(m), files(secrets), stat600)
	if err != nil || c.SonarrAPIKey != "1-key" || len(c.Warnings) != 1 || strings.Contains(c.Warnings[0], "env-key") {
		t.Fatalf("both: %q %v %v", c.SonarrAPIKey, c.Warnings, err)
	}
}

func TestBlankEnvKeyRefusedAndCleared(t *testing.T) {
	m := base()
	delete(m, EnvSonarrKeyFile)
	m[EnvSonarrKey] = "   "
	t.Setenv(EnvSonarrKey, "   ")
	if _, err := Load(nil, env(m), files(secrets), stat600); err == nil {
		t.Fatal("blank env key accepted")
	}
	if _, ok := os.LookupEnv(EnvSonarrKey); ok {
		t.Error("blank key still in the process environment")
	}
}

// The settings of a deployment made before the rename (D22) still load, each
// with one warning that names its replacement, and a new name wins over an old.
func TestLegacyNamesStillRead(t *testing.T) {
	if LegacyName(EnvSonarrURL) != "SONARR_MCP_SONARR_URL" || LegacyName("PATH") != "" {
		t.Fatalf("LegacyName: %q %q", LegacyName(EnvSonarrURL), LegacyName("PATH"))
	}
	want, err := Load(nil, env(base()), files(secrets), stat600)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]string{LegacyName(EnvWrites): "false", LegacyName(EnvDelete): "true", LegacyName(EnvDataDir): "/old"}
	for k, v := range base() {
		old[LegacyName(k)] = v
	}
	c, err := Load(nil, env(old), files(secrets), stat600)
	if err != nil {
		t.Fatalf("old names: %v", err)
	}
	if c.PublicURL != want.PublicURL || c.SonarrURL != want.SonarrURL || c.SonarrAPIKey != want.SonarrAPIKey || string(c.SessionKey) != string(want.SessionKey) {
		t.Errorf("old names loaded differently: %+v", c)
	}
	if c.Writes || !c.Delete || c.DataDir != "/old" || DataDirFrom(env(old)) != "/old" {
		t.Errorf("old flags or data dir not read: writes=%v delete=%v dir=%q", c.Writes, c.Delete, c.DataDir)
	}
	if len(c.Warnings) != len(old) {
		t.Errorf("want one warning per old name (%d), got %d: %v", len(old), len(c.Warnings), c.Warnings)
	}
	for _, w := range c.Warnings {
		if !strings.HasPrefix(w, "SONARR_MCP_") || !strings.Contains(w, "ARR_MCP_") || strings.Contains(w, "1-key") {
			t.Errorf("warning should name the old and new setting and no value: %q", w)
		}
	}

	both := base()
	both[LegacyName(EnvSonarrURL)] = "http://old:8989"
	both[LegacyName(EnvWrites)] = "false"
	both[EnvWrites] = "true"
	c, err = Load(nil, env(both), files(secrets), stat600)
	if err != nil || c.SonarrURL != "http://sonarr:8989" || !c.Writes || len(c.Warnings) != 0 {
		t.Errorf("the new name must win without a warning: %q writes=%v %v %v", c.SonarrURL, c.Writes, c.Warnings, err)
	}
}

// An API key given under the old variable name is cleared from the process
// environment like the new one.
func TestLegacyEnvKeyCleared(t *testing.T) {
	old := LegacyName(EnvSonarrKey)
	m := map[string]string{}
	for k, v := range base() {
		m[LegacyName(k)] = v
	}
	delete(m, LegacyName(EnvSonarrKeyFile))
	m[old] = "env-key"
	t.Setenv(old, "env-key")
	c, err := Load(nil, env(m), files(secrets), stat600)
	if err != nil || c.SonarrAPIKey != "env-key" {
		t.Fatalf("old env key: %q %v", c.SonarrAPIKey, err)
	}
	if _, ok := os.LookupEnv(old); ok {
		t.Error("API key still in the process environment under its old name")
	}
}

// An app is on when its URL is set, each app has its own key, and at least
// one app is required (multi-app.md §3).
func TestApps(t *testing.T) {
	both := base()
	both[EnvAppURL("radarr")] = "http://radarr:7878/"
	both[EnvAppKeyFile("radarr")] = "/k/radarr"
	f := map[string]string{"/k/api": "1-key", "/k/session": strings.Repeat("s", 32), "/k/radarr": "2-key"}
	c, err := Load(nil, env(both), files(f), stat600)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.AppList(), ","); got != "sonarr,radarr" {
		t.Fatalf("apps %q", got)
	}
	r, ok := c.App("radarr")
	if !ok || r.URL != "http://radarr:7878" || r.APIKey != "2-key" || c.SonarrAPIKey != "1-key" {
		t.Errorf("radarr %+v, sonarr key %q", r, c.SonarrAPIKey)
	}

	only := map[string]string{EnvPublicURL: "https://arr-mcp.example.net", EnvSessionKeyFile: "/k/session",
		EnvAppURL("radarr"): "http://radarr:7878", EnvAppKey("radarr"): "2-key"}
	c, err = Load(nil, env(only), files(f), stat600)
	if err != nil || strings.Join(c.AppList(), ",") != "radarr" || c.SonarrURL != "" {
		t.Errorf("Radarr alone: %v %v %q", c.AppList(), err, c.SonarrURL)
	}

	for name, m := range map[string]map[string]string{
		"no app":          {EnvPublicURL: "https://arr-mcp.example.net", EnvSessionKeyFile: "/k/session"},
		"url without key": {EnvPublicURL: "https://arr-mcp.example.net", EnvSessionKeyFile: "/k/session", EnvAppURL("radarr"): "http://radarr:7878"},
		"key without url": {EnvPublicURL: "https://arr-mcp.example.net", EnvSessionKeyFile: "/k/session", EnvSonarrURL: "http://sonarr:8989", EnvSonarrKeyFile: "/k/api", EnvAppKeyFile("radarr"): "/k/radarr"},
	} {
		_, err := Load(nil, env(m), files(f), stat600)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if name != "no app" && !strings.Contains(err.Error(), "RADARR") {
			t.Errorf("%s: the error should name the app's setting: %v", name, err)
		}
		if strings.Contains(err.Error(), "2-key") || strings.Contains(err.Error(), "1-key") {
			t.Errorf("%s: a key in the error: %v", name, err)
		}
	}

	// Every other app is configured the same way, in the fixed order of
	// AppNames, and may be the only app.
	for _, app := range AppNames[2:] {
		m := base()
		m[EnvAppURL(app)] = "http://" + app + ":1234/"
		m[EnvAppKey(app)] = "3-key"
		c, err := Load(nil, env(m), files(f), stat600)
		if err != nil || strings.Join(c.AppList(), ",") != "sonarr,"+app {
			t.Errorf("%s beside Sonarr: %v %v", app, c.AppList(), err)
		}
		if a, ok := c.App(app); !ok || a.URL != "http://"+app+":1234" || a.APIKey != "3-key" {
			t.Errorf("%s: %+v", app, a)
		}
		alone := map[string]string{EnvPublicURL: "https://arr-mcp.example.net", EnvSessionKeyFile: "/k/session",
			EnvAppURL(app): "http://" + app + ":1234", EnvAppKey(app): "3-key"}
		if c, err = Load(nil, env(alone), files(f), stat600); err != nil || strings.Join(c.AppList(), ",") != app {
			t.Errorf("%s alone: %v %v", app, c.AppList(), err)
		}
		if LegacyName(EnvAppURL(app)) != "" {
			t.Errorf("%s has an old-name setting", app)
		}
	}

	// A setting added after the rename never had an old name (D22).
	if LegacyName(EnvAppURL("radarr")) != "" {
		t.Error("a Radarr setting has no SONARR_MCP_ name")
	}
	old := map[string]string{EnvPublicURL: "https://arr-mcp.example.net", EnvSessionKeyFile: "/k/session",
		"SONARR_MCP_RADARR_URL": "http://radarr:7878", "SONARR_MCP_RADARR_API_KEY": "2-key"}
	if _, err := Load(nil, env(old), files(f), stat600); err == nil {
		t.Error("SONARR_MCP_RADARR_URL must not be read")
	}
}
