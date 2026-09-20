package analytics_test

import (
	"os"
	"testing"

	"github.com/onoja123/analyticsport/internal/testsupport"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testsupport.Cleanup()
	os.Exit(code)
}
