package handlers

import (
	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/diff"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"errors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func eventReject(c *gin.Context, err error) {
	if errors.Is(err, errGoldenChanged) {
		c.JSON(409, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, errGoldenForbidden) {
		c.JSON(403, gin.H{"error": err.Error()})
		return
	}
	var e *diff.EventInjectionValidationError
	if errors.As(err, &e) {
		c.JSON(e.HTTPStatus, e)
		return
	}
	c.JSON(500, gin.H{"error": err.Error()})
}

// 固化时使用源版本，编辑后按产品默认版本检查。执行时按实际目标版本再次验证。
func validateSavedEvents(tx *gorm.DB, pid, version uint, arch uint64, records []models.RpcRecord, mocks map[uint64][]agentproto.MockRuleDownstream, plans []agentproto.EventInjectionPlan, blind []uint64) ([]agentproto.EventInjectionPlan, map[uint64]bool, error) {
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
	_, _, err = validateSavedEvents(tx, suite.ProductID, 0, suite.ArchProcessID, records, mocks, plans, nil)
	return err
}

var errGoldenChanged = errors.New("409 用例状态已变化，请刷新套件后重试")
var errGoldenForbidden = errors.New("403 无权修改他人草稿或团队基线")

func newGoldenItemStatus(c *gin.Context, raw string, canManage, allowDisabled bool) (string, bool) {
	fallback := models.GoldenItemStatusDraft
	if canManage {
		fallback = models.GoldenItemStatusActive
	}
	status, err := normalizeMutatedItemStatus(raw, fallback)
	if err != nil || !allowDisabled && status == models.GoldenItemStatusDisabled {
		c.JSON(400, gin.H{"error": "无效用例状态"})
		return "", false
	}
	if status != models.GoldenItemStatusDraft && !canManage {
		c.JSON(403, gin.H{"error": "没有团队基线维护权限，请保存为个人草稿"})
		return "", false
	}
	return status, true
}

// 与转正、停用共用套件行锁，防止旧草稿请求覆盖已生效条目。
func checkGoldenEdit(tx *gorm.DB, uc *commonAuth.UserContext, item *models.GoldenSuiteItem, previous, target string) error {
	var suite models.GoldenSuite
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&suite, item.SuiteID).Error; err != nil {
		return err
	}
	var current models.GoldenSuiteItem
	if err := tx.Select("id,created_by,item_status").Where("id=? AND suite_id=?", item.ID, suite.ID).First(&current).Error; err != nil {
		return err
	}
	if current.ItemStatus != previous {
		return errGoldenChanged
	}
	if uc != nil && current.CreatedBy == uc.UserID && current.ItemStatus == models.GoldenItemStatusDraft && target == models.GoldenItemStatusDraft {
		return nil
	}
	if !canManageGoldenSuiteActiveItems(tx.Statement.Context, tx, suite.ArchProcessID, uc) {
		return errGoldenForbidden
	}
	return nil
}

func changeGoldenItem(tx *gorm.DB, uc *commonAuth.UserContext, item *models.GoldenSuiteItem, remove bool) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := checkGoldenEdit(tx, uc, item, item.ItemStatus, item.ItemStatus); err != nil {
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
		if item.ItemStatus == models.GoldenItemStatusDraft {
			return nil
		}
		_, err := refreshSuiteActiveItemCountTx(tx, item.SuiteID)
		return err
	})
}
