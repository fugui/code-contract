package diff

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RediffTask 保留省略目标版本的调用方式。
func (s *ReplayScheduler) RediffTask(ctx context.Context, id uint64, paths []string, userID uint, admin bool, productID ...uint) (*models.ReplayTask, error) {
	var pid uint
	if len(productID) > 0 {
		pid = productID[0]
	}
	return s.RediffVersion(ctx, id, paths, userID, admin, pid, 0)
}

// RediffVersion 使用选定版本在内存中重算。原任务、原条目和黄金期望均只读。
func (s *ReplayScheduler) RediffVersion(ctx context.Context, id uint64, paths []string, userID uint, admin bool, pid, vid uint) (*models.ReplayTask, error) {
	db := s.db.WithContext(ctx)
	q := db.Where("id=?", id)
	if pid != 0 {
		q = q.Where("product_id=?", pid)
	}
	var task models.ReplayTask
	if err := q.Preload("GoldenSuite").First(&task).Error; err != nil {
		return nil, ErrTaskNotFound
	}
	if !admin && task.OwnerID != userID {
		return nil, errors.New("403 Forbidden: 无权操作他人重放任务")
	}
	pid = task.ProductID
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		return nil, err
	}
	dec := s.dec
	if ready {
		if task.LifecycleState != "COMPLETED" {
			return nil, fmt.Errorf("只能重比已完成任务: %w", models.ErrVersionConflict)
		}
		dec, err = decoder.LoadVersion(db, pid, vid)
		if err != nil {
			return nil, err
		}
		ref := dec.Snapshot(pid)
		if ref.Fingerprint == "" {
			return nil, fmt.Errorf("%w: 所选版本尚未发布", ErrReplayContract)
		}
		task.VersionID, task.DecoderFingerprint = ref.VersionID, ref.Fingerprint
	} else if vid != 0 {
		return nil, models.ErrVersionConflict
	}
	var items []models.ReplayItem
	if err := db.Where("task_id=?", id).Order("seq_no").Find(&items).Error; err != nil {
		return nil, err
	}
	if ready && (len(items) == 0 || len(items) != task.TotalRequests) {
		return nil, fmt.Errorf("%w: 原任务条目不完整", ErrReplayContract)
	}
	if len(paths) == 0 {
		_ = json.Unmarshal(task.ExtraIgnorePaths, &paths)
	}
	var suitePaths []string
	if task.GoldenSuite != nil {
		if task.GoldenSuite.ProductID != pid {
			return nil, ErrTaskNotFound
		}
		_ = json.Unmarshal(task.GoldenSuite.ExtraIgnorePaths, &suitePaths)
	}
	ignore := appendUniqueIgnorePaths(suitePaths, paths)
	started := time.Now()
	statuses := make([]string, 0, len(items))
	task.PassedRequests = 0
	for i := range items {
		item := &items[i]
		switch item.ResultStatus {
		case models.ReplayResultError, models.ReplayResultTimeout, models.ReplayResultMockMiss:
			// 原执行失败的条目没有完整输入，维持原判。
		default:
			if err := rediffItem(db, dec, &task, item, ignore); err != nil {
				return nil, err
			}
		}
		if item.ResultStatus == models.ReplayResultPass {
			task.PassedRequests++
		}
		statuses = append(statuses, item.ResultStatus)
		item.ID = 0
		item.CreatedAt = started
	}
	task.ResultStatus = AggregateReplayStatus(statuses)
	if paths == nil {
		paths = []string{}
	}
	task.ExtraIgnorePaths, _ = json.Marshal(paths)
	task.ID = 0
	task.RediffOfTaskID = &id
	task.TaskNo = fmt.Sprintf("REDIFF_%d_%d", id, started.UnixNano())
	task.TriggerSource = models.TriggerSourceManual
	task.CreatedBy, task.OwnerID = userID, userID
	task.LifecycleState = "COMPLETED"
	finished := time.Now()
	task.CreatedAt, task.UpdatedAt = started, finished
	task.StartedAt, task.FinishedAt = &started, &finished
	task.GoldenSuite = nil
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(clause.Associations).Create(&task).Error; err != nil {
			return err
		}
		for i := range items {
			items[i].TaskID = task.ID
		}
		if len(items) == 0 {
			return nil
		}
		return tx.Omit(clause.Associations).CreateInBatches(items, 128).Error
	})
	if err != nil {
		return nil, err
	}
	hydrated := []models.ReplayTask{task}
	hydrateReplayTasks(ctx, db, hydrated)
	return &hydrated[0], nil
}

func rediffItem(db *gorm.DB, dec *decoder.Registry, t *models.ReplayTask, it *models.ReplayItem, ignore []string) error {
	detail := &agentproto.ReplayItemDetail{ActualRspHex: hex.EncodeToString(it.RawActualPacket), Status: models.ReplayResultPass}
	_ = json.Unmarshal(it.MockTrace, &detail.MockTrace)
	var result evaluatedReplayItem
	pid := t.ProductID
	scoped := dec.FrozenVersion(pid).VersionID != 0
	switch {
	case it.RecordID != nil:
		var rec models.RpcRecord
		q := db.Where("id=? AND product_id=?", *it.RecordID, pid)
		if t.SessionID != nil {
			q = q.Where("session_id=?", *t.SessionID)
		}
		if err := q.First(&rec).Error; err != nil {
			return ErrTaskNotFound
		}
		if err := checkPacket(dec, pid, it.ServiceName, it.Operation, rec.RawReqPacket, true); err != nil {
			return err
		}
		result = evaluateReplayItemForProduct(dec, pid, it.ServiceName, it.Operation, rec.ExchangeType, rec.RawReqPacket, rec.RawRspPacket, detail, true, "", ignore)
	case it.SuiteItemID != nil:
		var golden models.GoldenSuiteItem
		q := db.Where("id=?", *it.SuiteItemID)
		if t.GoldenSuiteID != nil {
			q = q.Where("suite_id=?", *t.GoldenSuiteID)
		} else if scoped {
			return ErrTaskNotFound
		}
		if err := q.First(&golden).Error; err != nil {
			return ErrTaskNotFound
		}
		if err := (&ReplayScheduler{dec: dec}).validateCases(pid, []models.GoldenSuiteItem{golden}); err != nil {
			return err
		}
		var masks []models.MaskRule
		_ = json.Unmarshal(golden.MaskRulesJSON, &masks)
		for _, mask := range masks {
			if p := strings.TrimSpace(mask.Path); p != "" {
				ignore = appendUniqueIgnorePaths(ignore, []string{p, strings.TrimPrefix(p, "rsp.")})
			}
		}
		it.VerificationMode = golden.VerificationMode
		result = evaluateGoldenItemForProduct(dec, pid, golden, detail, true, "", ignore)
	default:
		if scoped {
			return ErrTaskNotFound
		}
		result.ResultStatus = models.ReplayResultError
		result.ErrorMessage = "缺少原报文或黄金期望"
	}
	it.ResultStatus, it.ErrorMessage, it.FailedLayer = result.ResultStatus, SanitizeTextForPG(result.ErrorMessage), result.FailedLayer
	it.ActualStatus = models.U64Numeric(result.ActualStatus)
	it.ActualPayload = SanitizeNullableJSONBytes(result.ActualPayload)
	fieldDiffsBytes, _ := json.Marshal(result.FieldDiffs)
	it.FieldDiffs = SanitizeJSONBytesOrEmptyArray(fieldDiffsBytes)
	assertionBytes, _ := json.Marshal(result.AssertionResults)
	it.AssertionResults = SanitizeJSONBytesOrEmptyArray(assertionBytes)
	sanitizeReplayItemForPG(it)
	return nil
}
