package models

import (
	"os"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"

	"gorm.io/gorm"
)

const contractSchemaTemplateKey = "contract_full_schema_v1"

func TestMain(m *testing.M) {
	os.Exit(testdb.RunMain(m))
}

func setupContractModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, contractSchemaTemplateKey, SetupWithDB)
	DB = db
	return db
}
