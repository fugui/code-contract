package versions

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

// RunUpgrade 预检只读。演练在外层事务回滚，验证失败直接返回原错误。
func RunUpgrade(db *gorm.DB, mode string, out io.Writer) error {
	if mode != "check" && mode != "rehearse" && mode != "apply" {
		return errors.New("升级模式只支持 check、rehearse 和 apply")
	}
	report, err := models.InspectContractPools(db)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if mode == "check" {
		return nil
	}
	rollback := errors.New("演练后回滚")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '5s'").Error; err != nil {
			return err
		}
		if err := models.PreparePoolSchema(tx); err != nil {
			return err
		}
		if err := models.UpgradeContractPools(tx, verifyProductPool); err != nil {
			return err
		}
		if mode == "apply" {
			return nil
		}
		return rollback
	})
	if errors.Is(err, rollback) {
		return nil
	}
	return err
}

func verifyProductPool(tx *gorm.DB, v models.ProductVersion) error {
	var schemas []models.ProtoSchema
	if err := tx.Where("product_id=? AND version_id=? AND is_active", v.ProductID, v.ID).Order("id").Find(&schemas).Error; err != nil {
		return err
	}
	var operations []models.ProtoOperation
	if err := tx.Where("product_id=? AND version_id=? AND is_active", v.ProductID, v.ID).Find(&operations).Error; err != nil {
		return err
	}
	bySchema := make(map[uint64][]models.ProtoOperation)
	for _, s := range schemas {
		if fmt.Sprintf("%x", sha256.Sum256(s.DescriptorBytes)) != s.FileSHA256 {
			return fmt.Errorf("%w: 描述集 %d 校验和不符", models.ErrUnknownSource, s.ID)
		}
		var set descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(s.DescriptorBytes, &set); err != nil || len(set.File) == 0 {
			return fmt.Errorf("描述集 %d 无法解析", s.ID)
		}
		bySchema[s.ID] = nil
	}
	for _, op := range operations {
		if _, ok := bySchema[op.SchemaID]; !ok {
			return fmt.Errorf("生效方法 %d 关联了未生效描述集", op.ID)
		}
		bySchema[op.SchemaID] = append(bySchema[op.SchemaID], op)
	}
	return new(decoder.Registry).CompileTrialPool(schemas, bySchema)
}
