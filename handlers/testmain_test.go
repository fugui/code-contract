package handlers_test

import (
	"os"
	"testing"

	"code-common/backend/testdb"
)

func TestMain(m *testing.M) {
	os.Exit(testdb.RunMain(m))
}
