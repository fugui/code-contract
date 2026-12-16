package models

import (
	"os"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"

	"gorm.io/gorm"
)

const contractSchemaTemplateKey = "contract_full_schema_v2"

func TestMain(m *testing.M) {
	os.Exit(testdb.RunMain(m))
}

func setupContractModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, contractSchemaTemplateKey, SetupWithDB)
	DB = db
	return db
}

func seedModelDefaultPool(t *testing.T, db *gorm.DB, code string) (TestProductTreeFixtures, ProductVersion) {
	t.Helper()
	tree, err := SeedTestProductTree(db, code, nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree(%s) 失败: %v", code, err)
	}
	v, err := ResolveProductVersion(db, tree.Product.ID, 0, true)
	if err != nil {
		t.Fatalf("ResolveProductVersion(%s) 失败: %v", code, err)
	}
	return tree, v
}
