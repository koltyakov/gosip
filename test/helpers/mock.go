package helpers

import (
	"fmt"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/koltyakov/gosip/test/spmock"
)

// Test target environment switch.
//
//	GOSIP_TEST_ENV=mock (default) - in-process SharePoint mock, no environment required
//	GOSIP_TEST_ENV=live           - real SharePoint using private configs in ./config
//
// The variable can be set in the shell or in the repository root `.env` file.
// SPAUTH_CI=true (CI pipelines) implies live mode.
const testEnvVar = "GOSIP_TEST_ENV"

var loadDotEnvOnce sync.Once

// LoadDotEnv loads KEY=VALUE pairs from the repository root `.env` file,
// variables already set in the environment take precedence
func LoadDotEnv() {
	loadDotEnvOnce.Do(func() {
		_, filename, _, _ := runtime.Caller(0)
		data, err := os.ReadFile(path.Join(path.Dir(filename), "../..", ".env"))
		if err != nil {
			return
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			if _, set := os.LookupEnv(key); !set {
				_ = os.Setenv(key, strings.Trim(strings.TrimSpace(val), `"'`))
			}
		}
	})
}

// LiveMode reports whether tests target a real SharePoint environment
// instead of the in-process SharePoint mock
func LiveMode() bool {
	LoadDotEnv()
	return strings.EqualFold(os.Getenv(testEnvVar), "live") || os.Getenv("SPAUTH_CI") == "true"
}

// RunMocked runs package tests against the SharePoint mock unless LiveMode is on.
// Mock private configs for every strategy are written to a temporary folder and
// passed to configure, which should point package config paths to them.
// Temporary folder is also used as TMPDIR, isolating token and cookie disk caches.
// In live mode tests run as is, reading private configs from ./config.
func RunMocked(m *testing.M, configure func(srv *spmock.Server, configs map[string]string)) int {
	if LiveMode() {
		return m.Run()
	}

	dir, err := os.MkdirTemp("", "gosip-spmock-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "spmock: %s\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	configs, err := spmock.WriteConfigs(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "spmock: %s\n", err)
		return 1
	}

	prevTmp, hadTmp := os.LookupEnv("TMPDIR")
	_ = os.Setenv("TMPDIR", dir)
	defer func() {
		if hadTmp {
			_ = os.Setenv("TMPDIR", prevTmp)
		} else {
			_ = os.Unsetenv("TMPDIR")
		}
	}()

	srv := spmock.Start()
	defer srv.Close()

	if configure != nil {
		configure(srv, configs)
	}
	return m.Run()
}
