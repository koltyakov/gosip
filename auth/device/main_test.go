package device

import (
	"os"
	"testing"

	h "github.com/koltyakov/gosip/test/helpers"
	"github.com/koltyakov/gosip/test/spmock"
)

// TestMain runs the package tests against the SharePoint mock, unless live mode is enabled
func TestMain(m *testing.M) {
	os.Exit(h.RunMocked(m, func(_ *spmock.Server, configs map[string]string) {
		// RunMocked sets TMPDIR. Windows resolves os.TempDir using TMP.
		if err := os.Setenv("TMP", os.Getenv("TMPDIR")); err != nil {
			panic(err)
		}
		cnfgPath = configs["spo-device"]
	}))
}
