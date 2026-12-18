package handlers

import (
	"code-contract/internal/server/diff"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"errors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func eventReject(c *gin.Context, err error) {
	var e *diff.EventInjectionValidationError
	if errors.As(err, &e) {
		c.JSON(e.HTTPStatus, gin.H{"error": e.Message, "code": e.Code})
		return
	}
	c.JSON(500, gin.H{"error": err.Error()})
}

// 固化时使用源版本，编辑后按产品默认版本检查。执行时按实际目标版本再次验证。
func validateSavedEvents(tx *gorm.DB, pid, version uint, arch uint64, records []models.RpcRecord, mocks map[uint64][]agentproto.MockRuleDownstream, plans []agentproto.EventInjectionPlan, blind bool) ([]agentproto.EventInjectionPlan, map[uint64]bool, error) {
	if version == 0 {
		var v models.ProductVersion
		if err := tx.Where("product_id=? AND is_default", pid).Limit(1).Find(&v).Error; err != nil {
			return nil, nil, err
		}
		version = v.ID
	}
	bindings, err := models.EffectiveEventBindings(tx, pid, version)
	if err != nil {
		return nil, nil, err
	}
	dec := GlobalDecoderRegistry
	if len(plans) > 0 && version > 0 && dec != nil {
		dec, err = dec.ForVersion(pid, version)
		if err != nil {
			return nil, nil, err
		}
	}
	validated, err := diff.ValidateEventInjectionPlans(diff.EventInjectionValidationInput{Records: records, Plans: plans, AllowedBindings: bindings, MockActionIDs: diff.ExtractMockActionIDsByPrecondition(dec, pid, mocks)})
	if err != nil {
		return nil, nil, err
	}
	skipped, err := diff.CheckReplayCoverage(dec, pid, arch, records, bindings, validated, mocks, blind)
	return validated, skipped, err
}

func validateActiveEvents(tx *gorm.DB, suiteID uint64) error {
	var suite models.GoldenSuite
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&suite, suiteID).Error; err != nil {
		return err
	}
	if err := tx.Where("suite_id=? AND item_status=?", suiteID, models.GoldenItemStatusActive).Order("order_no ASC").Find(&suite.Items).Error; err != nil {
		return err
	}
	records, plans := diff.BuildGoldenSuiteEventPlans(suite.Items)
	mocks, err := diff.GoldenMocks(suite.Items)
	if err != nil {
		return err
	}
	_, _, err = validateSavedEvents(tx, suite.ProductID, 0, suite.ArchProcessID, records, mocks, plans, false)
	return err
}

func changeGoldenItem(tx *gorm.DB, item *models.GoldenSuiteItem, remove bool) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		var suite models.GoldenSuite
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&suite, item.SuiteID).Error; err != nil {
			return err
		}
		q := tx.Model(&models.GoldenSuiteItem{}).Where("id=? AND suite_id=?", item.ID, item.SuiteID)
		if remove {
			if err := q.Delete(item).Error; err != nil {
				return err
			}
		} else if err := q.Select("name", "order_no", "mask_rules_json", "updated_at").Updates(item).Error; err != nil {
			return err
		}
		_, err := refreshSuiteActiveItemCountTx(tx, item.SuiteID)
		return err
	})
}
