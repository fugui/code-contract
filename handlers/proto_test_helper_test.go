package handlers_test

import (
	"context"
	"testing"

	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/protodoc"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func ensureTestHelperPool(t *testing.T, db *gorm.DB, productID uint) (uint, models.ProductVersion) {
	t.Helper()
	if productID == 0 {
		var prod models.PlatformArchElement
		if err := db.Where("type = ?", models.ArchElemTypeProduct).Order("id ASC").First(&prod).Error; err == nil && prod.ID > 0 {
			productID = prod.ID
		} else {
			tree, ver := testutil.SeedDefaultPool(t, db, "TEST_DEFAULT")
			return tree.Product.ID, ver
		}
	}
	return productID, testutil.EnsureDefaultVersion(t, db, productID)
}

func compileTestProtoSchema(
	t *testing.T,
	db *gorm.DB,
	name string,
	category string,
	versionTag string,
	files map[string]string,
	autoActivate bool,
	allowBreaking bool,
	breakingReason string,
) (*models.ProtoSchema, []models.ProtoOperation, int, error) {
	t.Helper()
	return compileTestProtoSchemaForProduct(t, db, 0, name, category, versionTag, files, autoActivate, allowBreaking, breakingReason)
}

func compileTestProtoSchemaForProduct(
	t *testing.T,
	db *gorm.DB,
	productID uint,
	name string,
	category string,
	versionTag string,
	files map[string]string,
	autoActivate bool,
	allowBreaking bool,
	breakingReason string,
) (*models.ProtoSchema, []models.ProtoOperation, int, error) {
	t.Helper()
	globalReg, err := handlers.GetDecoderRegistry()
	if err != nil {
		return nil, nil, 0, err
	}
	pid, ver := ensureTestHelperPool(t, db, productID)
	var schema *models.ProtoSchema
	var ops []models.ProtoOperation
	var docCount int
	err = models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		var cErr error
		schema, ops, _, cErr = scopedReg.CompileAndSaveSchema(context.Background(), decoder.CompileProtoBundleInput{
			ProductID:      pid,
			Name:           name,
			Category:       category,
			VersionTag:     versionTag,
			Files:          files,
			AutoActivate:   autoActivate,
			AllowBreaking:  allowBreaking,
			BreakingReason: breakingReason,
			SourceType:     models.ProtoSourceGitSync,
			OperatorID:     1,
		})
		if cErr != nil {
			return cErr
		}
		docCount, _ = protodoc.RebuildForSchema(tx, schema)
		return nil
	})
	if err != nil {
		return nil, nil, 0, err
	}
	_ = globalReg.ReloadProduct(pid)
	return schema, ops, docCount, nil
}

func uploadTestProtoBytes(
	t *testing.T,
	db *gorm.DB,
	name string,
	fileName string,
	category string,
	rawBytes []byte,
	autoActivate bool,
	allowBreaking bool,
	breakingReason string,
) (*models.ProtoSchema, []models.ProtoOperation, int, error) {
	t.Helper()
	return uploadTestProtoBytesForProduct(t, db, 0, name, fileName, category, rawBytes, autoActivate, allowBreaking, breakingReason)
}

func uploadTestProtoBytesForProduct(
	t *testing.T,
	db *gorm.DB,
	productID uint,
	name string,
	fileName string,
	category string,
	rawBytes []byte,
	autoActivate bool,
	allowBreaking bool,
	breakingReason string,
) (*models.ProtoSchema, []models.ProtoOperation, int, error) {
	t.Helper()
	globalReg, err := handlers.GetDecoderRegistry()
	if err != nil {
		return nil, nil, 0, err
	}
	if category == "" {
		category = models.ProtoCategoryBusiness
	}
	pid, ver := ensureTestHelperPool(t, db, productID)
	var schema *models.ProtoSchema
	var ops []models.ProtoOperation
	var docCount int
	err = models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		var uErr error
		schema, ops, _, uErr = scopedReg.UploadSchema(decoder.UploadSchemaInput{
			ProductID:      pid,
			Name:           name,
			Category:       category,
			FileName:       fileName,
			RawBytes:       rawBytes,
			AutoActivate:   autoActivate,
			AllowBreaking:  allowBreaking,
			BreakingReason: breakingReason,
			SourceType:     models.ProtoSourceGitSync,
			OperatorID:     1,
		})
		if uErr != nil {
			return uErr
		}
		docCount, _ = protodoc.RebuildForSchema(tx, schema)
		return nil
	})
	if err != nil {
		return nil, nil, 0, err
	}
	_ = globalReg.ReloadProduct(pid)
	return schema, ops, docCount, nil
}
