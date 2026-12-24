package config

import "testing"

func TestLoad_AllowsGeneratedCredentials(t *testing.T) {
	t.Setenv("LIBRARY_PATH", "/books")
	t.Setenv("SESSION_SECRET", "")

	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.SessionSecret != "" {
		t.Errorf("SessionSecret = %q, want empty", c.SessionSecret)
	}
	if c.LogLevel != "info" || c.LogHTTP {
		t.Errorf("logging defaults = (%q, %t), want (info, false)", c.LogLevel, c.LogHTTP)
	}
}

func TestDataDir_DefaultAndOverride(t *testing.T) {
	t.Setenv("DATA_DIR", "")
	if got := DataDir(); got != "/data" {
		t.Errorf("DataDir() = %q, want /data", got)
	}
	t.Setenv("DATA_DIR", "/state")
	if got := DataDir(); got != "/state" {
		t.Errorf("DataDir() = %q, want /state", got)
	}
}

func TestLoad_LoggingDefaultsAndOverrides(t *testing.T) {
	t.Setenv("LIBRARY_PATH", "/books")
	t.Setenv("LOG_LEVEL", "DEBUG")
	t.Setenv("LOG_HTTP", "true")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.LogLevel != "DEBUG" || !c.LogHTTP {
		t.Fatalf("logging config = (%q, %t), want (DEBUG, true)", c.LogLevel, c.LogHTTP)
	}
}

func TestLoad_InvalidLoggingConfiguration(t *testing.T) {
	t.Setenv("LIBRARY_PATH", "/books")
	t.Setenv("LOG_LEVEL", "verbose")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with invalid LOG_LEVEL")
	}
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("LOG_HTTP", "sometimes")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with invalid LOG_HTTP")
	}
}

func TestLoad_DebugConfiguration(t *testing.T) {
	t.Setenv("DEBUG_ENABLED", "")
	t.Setenv("DEBUG_ADDR", "")
	cfg, err := Load()
	if err != nil || cfg.DebugEnabled || cfg.DebugAddr != "127.0.0.1:8081" {
		t.Fatalf("debug defaults = %+v, %v", cfg, err)
	}
	t.Setenv("DEBUG_ENABLED", "true")
	t.Setenv("DEBUG_ADDR", "192.168.1.10:9090")
	cfg, err = Load()
	if err != nil || !cfg.DebugEnabled || cfg.DebugAddr != "192.168.1.10:9090" {
		t.Fatalf("debug override = %+v, %v", cfg, err)
	}
	for _, addr := range []string{":8081", "localhost", "localhost:0", "localhost:99999"} {
		t.Setenv("DEBUG_ADDR", addr)
		if _, err := Load(); err == nil {
			t.Errorf("Load accepted debug address %q", addr)
		}
	}
	t.Setenv("DEBUG_ENABLED", "invalid")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted invalid DEBUG_ENABLED")
	}
}
