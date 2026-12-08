package testutil

import (
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"

	"gorm.io/gorm"
)

const contractSchemaTemplateKey = "contract_full_schema_v1"

// SetupContractDB 创建并初始化物理隔离测试库（启用 testdb.RunMain 时自动复用进程级模板库）。
func SetupContractDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, contractSchemaTemplateKey, func(tplDB *gorm.DB) error {
		return models.SetupWithDB(tplDB)
	})
	models.DB = db
	return db
}
