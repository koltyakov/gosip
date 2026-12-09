package azurecreds

import (
	"os"
	"testing"

	h "github.com/koltyakov/gosip/test/helpers"
	"github.com/koltyakov/gosip/test/spmock"
)

// TestMain runs the package tests against the SharePoint mock, unless live mode is enabled
func TestMain(m *testing.M) {
	os.Exit(h.RunMocked(m, func(_ *spmock.Server, configs map[string]string) {
		cnfgPath = configs["spo-azurecreds"]
	}))
}
