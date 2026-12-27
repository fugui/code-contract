package mutation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Actor 表示发起变异/黄金套件操作的调用者身份。
type Actor struct {
	UserID  uint
	IsAdmin bool
}

// HTTPServiceError 表示携带显式 HTTP 状态码与可选错误码的服务层错误。
type HTTPServiceError struct {
	Status  int
	Code    string
	Message string
}

func (e *HTTPServiceError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// NewHTTPServiceError 构造携带 HTTP 状态码的服务层错误。
func NewHTTPServiceError(status int, message string) *HTTPServiceError {
	return &HTTPServiceError{Status: status, Message: message}
}

// NewCodedHTTPServiceError 构造携带 HTTP 状态码和业务码的服务层错误。
func NewCodedHTTPServiceError(status int, code, message string) *HTTPServiceError {
	return &HTTPServiceError{Status: status, Code: code, Message: message}
}

var (
	ErrGoldenChanged   = errors.New("409 用例状态已变化，请刷新套件后重试")
	ErrGoldenForbidden = errors.New("403 无权修改他人草稿或团队基线")
)

// ReqHeadSummaryDTO CROS RPC 请求头摘要 DTO。
type ReqHeadSummaryDTO struct {
	SNO             uint64 `json:"sno"`
	MsgStructVer    uint16 `json:"msg_struct_ver"`
	ReqHeadLen      uint16 `json:"req_head_len"`
	ReqType         uint8  `json:"req_type"`
	TransportProto  uint8  `json:"transport_proto"`
	ServiceName     string `json:"service_name"`
	Operation       string `json:"operation"`
	ExtendHeadCount int    `json:"extend_head_count"`
	HasSendTime     bool   `json:"has_send_timestamp"`
}

func applyProductScope(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("product_id = ?", productID)
}

func applyProcessProductScope(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("EXISTS (SELECT 1 FROM contract_agents a WHERE a.id = contract_processes.agent_id AND a.product_id = ?)", productID)
}

func findGoldenSuiteInProduct(db *gorm.DB, productID uint, suiteID uint64) (*models.GoldenSuite, error) {
	var suite models.GoldenSuite
	if err := db.Where("id = ? AND product_id = ?", suiteID, productID).First(&suite).Error; err != nil {
		return nil, err
	}
	return &suite, nil
}

// CanManageGoldenSuiteActiveItems 判定用户是否具备指定架构进程的黄金基线维护权限（管理员或关联模块负责人）。
func CanManageGoldenSuiteActiveItems(ctx context.Context, db *gorm.DB, archProcID uint64, actor Actor) bool {
	if actor.IsAdmin {
		return true
	}
	if actor.UserID == 0 || db == nil || archProcID == 0 {
		return false
	}
	var bindings []models.ModuleProcessBinding
	if err := db.WithContext(ctx).Where("arch_process_id = ?", archProcID).Find(&bindings).Error; err != nil {
		return false
	}
	for _, b := range bindings {
		if topology.IsUserElementStakeholder(db.WithContext(ctx), b.ModuleElementID, actor.UserID, true) {
			return true
		}
	}
	return false
}

// AllocateNextOrderNoLocked 在套件行锁下分配下一个连续执行序号。
func AllocateNextOrderNoLocked(tx *gorm.DB, suiteID uint64) (int, error) {
	var lockedSuite models.GoldenSuite
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedSuite, suiteID).Error; err != nil {
		return 0, err
	}
	var maxOrder int
	if err := tx.Model(&models.GoldenSuiteItem{}).
		Where("suite_id = ?", suiteID).
		Select("COALESCE(MAX(order_no), 0)").
		Scan(&maxOrder).Error; err != nil {
		return 0, err
	}
	return maxOrder + 1, nil
}

// ValidateSavedEvents 固化时使用源版本，编辑后按产品默认版本检查事件注入计划。
func ValidateSavedEvents(
	tx *gorm.DB,
	dec *decoder.Registry,
	pid, version uint,
	arch uint64,
	records []models.RpcRecord,
	mocks map[uint64][]agentproto.MockRuleDownstream,
	plans []agentproto.EventInjectionPlan,
	blind []uint64,
) ([]agentproto.EventInjectionPlan, map[uint64]bool, error) {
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
	effDec := dec
	if len(plans) > 0 && version > 0 && effDec != nil {
		effDec, err = effDec.ForVersion(pid, version)
		if err != nil {
			return nil, nil, err
		}
	}
	validated, err := diff.ValidateEventInjectionPlans(diff.EventInjectionValidationInput{
		Records:         records,
		Plans:           plans,
		AllowedBindings: bindings,
		MockActionIDs:   diff.ExtractMockActionIDsByPrecondition(effDec, pid, mocks),
	})
	if err != nil {
		return nil, nil, err
	}
	skipped, err := diff.CheckReplayCoverage(effDec, pid, arch, records, bindings, validated, mocks, blind)
	return validated, skipped, err
}

// ValidateActiveEvents 校验套件全部生效条目的事件依赖一致性。
func ValidateActiveEvents(tx *gorm.DB, dec *decoder.Registry, suiteID uint64) error {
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
	_, _, err = ValidateSavedEvents(tx, dec, suite.ProductID, 0, suite.ArchProcessID, records, mocks, plans, nil)
	return err
}

// RefreshSuiteActiveItemCountTx 在校验完生效事件后重算并回写套件的生效条目数。
func RefreshSuiteActiveItemCountTx(tx *gorm.DB, dec *decoder.Registry, suiteID uint64) (int, error) {
	if err := ValidateActiveEvents(tx, dec, suiteID); err != nil {
		return 0, err
	}
	var activeCount int64
	if err := tx.Model(&models.GoldenSuiteItem{}).
		Where("suite_id = ? AND item_status = ?", suiteID, models.GoldenItemStatusActive).
		Count(&activeCount).Error; err != nil {
		return 0, err
	}
	if err := tx.Model(&models.GoldenSuite{}).
		Where("id = ?", suiteID).
		Update("item_count", int(activeCount)).Error; err != nil {
		return 0, err
	}
	return int(activeCount), nil
}

// NormalizeMutatedItemStatus 归一化并校验黄金用例状态。
func NormalizeMutatedItemStatus(raw, fallback string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		v = fallback
	}
	switch v {
	case models.GoldenItemStatusActive, models.GoldenItemStatusDraft, models.GoldenItemStatusDisabled:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 item_status 值 %q", raw)
	}
}

// NormalizeVerificationMode 归一化并校验黄金用例校验模式。
func NormalizeVerificationMode(raw, fallback string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		v = fallback
	}
	switch v {
	case models.VerificationModeBaselineDiff, models.VerificationModeAssertionOnly:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 verification_mode 值 %q", raw)
	}
}

// ResolveNewGoldenItemStatus 解析新建用例的目标状态并校验团队基线权限。
func ResolveNewGoldenItemStatus(raw string, canManage, allowDisabled bool) (string, error) {
	fallback := models.GoldenItemStatusDraft
	if canManage {
		fallback = models.GoldenItemStatusActive
	}
	status, err := NormalizeMutatedItemStatus(raw, fallback)
	if err != nil || (!allowDisabled && status == models.GoldenItemStatusDisabled) {
		return "", NewHTTPServiceError(http.StatusBadRequest, "无效用例状态")
	}
	if status != models.GoldenItemStatusDraft && !canManage {
		return "", NewHTTPServiceError(http.StatusForbidden, "没有团队基线维护权限，请保存为个人草稿")
	}
	return status, nil
}

// CheckGoldenEdit 与转正、停用共用套件行锁，防止旧草稿请求覆盖已生效条目。
func CheckGoldenEdit(tx *gorm.DB, actor Actor, item *models.GoldenSuiteItem, previous, target string) error {
	var suite models.GoldenSuite
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&suite, item.SuiteID).Error; err != nil {
		return err
	}
	var current models.GoldenSuiteItem
	if err := tx.Select("id,created_by,item_status").Where("id=? AND suite_id=?", item.ID, suite.ID).First(&current).Error; err != nil {
		return err
	}
	if current.ItemStatus != previous {
		return ErrGoldenChanged
	}
	if actor.UserID != 0 && current.CreatedBy == actor.UserID && current.ItemStatus == models.GoldenItemStatusDraft && target == models.GoldenItemStatusDraft {
		return nil
	}
	if !CanManageGoldenSuiteActiveItems(tx.Statement.Context, tx, suite.ArchProcessID, actor) {
		return ErrGoldenForbidden
	}
	return nil
}

// ChangeGoldenItem 在套件行锁事务内修改或移除单条黄金用例。
func ChangeGoldenItem(tx *gorm.DB, dec *decoder.Registry, actor Actor, item *models.GoldenSuiteItem, remove bool) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := CheckGoldenEdit(tx, actor, item, item.ItemStatus, item.ItemStatus); err != nil {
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
		_, err := RefreshSuiteActiveItemCountTx(tx, dec, item.SuiteID)
		return err
	})
}

// BuildReqHeadSummary 解析原始 CROS 请求帧头摘要。
func BuildReqHeadSummary(rawReq []byte) *ReqHeadSummaryDTO {
	parsed, err := crosrpc.ParsePacket(rawReq)
	if err != nil || parsed == nil || parsed.Req == nil {
		return nil
	}
	return &ReqHeadSummaryDTO{
		SNO:             parsed.Comm.SNO,
		MsgStructVer:    parsed.Req.MsgStructVer,
		ReqHeadLen:      parsed.Req.ReqHeadLen,
		ReqType:         parsed.Req.ReqType,
		TransportProto:  parsed.Comm.TransportProto,
		ServiceName:     parsed.Req.ServiceName,
		Operation:       parsed.Req.Operation,
		ExtendHeadCount: len(parsed.ExtendHeads),
		HasSendTime:     parsed.Req.SendTimeStamp != nil,
	}
}

// DecodePacketPayloadToRawJSON 解码 CROS 报文载荷为 JSON（自动合并分片）。
func DecodePacketPayloadToRawJSON(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation string,
	msgType uint8,
	rawPacket []byte,
) (json.RawMessage, bool) {
	if dec == nil || len(rawPacket) < crosrpc.CommHeadLen {
		return json.RawMessage(`{}`), false
	}
	var mergedPayload []byte
	frames, splitErr := crosrpc.SplitFrames(rawPacket)
	if splitErr == nil && len(frames) > 0 {
		for _, fr := range frames {
			parsed, pErr := crosrpc.ParsePacket(fr)
			if pErr == nil && parsed != nil && len(fr) >= parsed.PayloadOffset {
				mergedPayload = append(mergedPayload, fr[parsed.PayloadOffset:]...)
			}
		}
	} else {
		parsed, pErr := crosrpc.ParsePacket(rawPacket)
		if pErr == nil && parsed != nil && len(rawPacket) >= parsed.PayloadOffset {
			mergedPayload = rawPacket[parsed.PayloadOffset:]
		}
	}

	res, hasUnknown := dec.DecodePayloadWithUnknownCheckForProduct(productID, serviceName, operation, msgType, mergedPayload)
	if len(res.JSONBytes) > 0 && json.Valid(res.JSONBytes) {
		return json.RawMessage(res.JSONBytes), hasUnknown
	}
	return json.RawMessage(`{}`), hasUnknown
}

// EvaluateContextEligibility 校验某条请求是否满足变异派生条件并返回其 Schema 树。
func EvaluateContextEligibility(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation, direction, exchangeType string,
	isReplayable, isTruncated bool,
	rawReq []byte,
) (bool, string, *decoder.OperationSchemaTreeDTO) {
	var tree *decoder.OperationSchemaTreeDTO
	var op *decoder.CompiledOperation
	if dec != nil && serviceName != "" && operation != "" {
		tDTO, foundOp, tErr := dec.GetOperationSchemaTreeByMethodForProduct(productID, serviceName, operation)
		if tErr == nil {
			tree = tDTO
			op = foundOp
		}
	}

	if direction != "" && direction != models.RpcDirIngress {
		return false, "仅支持基于 INGRESS 入站记录派生黄金用例", tree
	}
	if isTruncated {
		return false, fmt.Sprintf("种子请求帧已被截断 (%s)", diff.ErrCodeSeedFrameTruncated), tree
	}
	if !isReplayable || len(rawReq) < crosrpc.CommHeadLen {
		return false, fmt.Sprintf("种子记录不可重放或请求帧缺失 (%s)", diff.ErrCodeSeedFrameTruncated), tree
	}
	parsed, err := crosrpc.ParsePacket(rawReq)
	if err != nil || parsed == nil || parsed.IsTruncated {
		return false, fmt.Sprintf("种子请求帧头解析失败 (%s)", diff.ErrCodeSeedFrameTruncated), tree
	}
	if parsed.Comm.MsgType != crosrpc.MsgTypeReq || parsed.Req == nil {
		return false, fmt.Sprintf("仅支持普通 CROS 请求帧 (%s)", diff.ErrCodeUnsupportedMsgType), tree
	}
	if exchangeType == models.ExchangeOneway || parsed.Req.ReqType == crosrpc.ReqTypeOneway {
		return false, fmt.Sprintf("单向 Oneway 请求暂不支持变异派生 (%s)", diff.ErrCodeOnewayUnsupported), tree
	}
	if op != nil && (op.ClientStreaming || op.ServerStreaming) {
		return false, fmt.Sprintf("流式接口暂不支持单包变异派生 (%s)", diff.ErrCodeStreamingUnsupported), tree
	}
	if op == nil || op.ReqDesc == nil {
		return false, fmt.Sprintf("未找到有效的 Protobuf 请求描述符 (%s)", diff.ErrCodeSchemaNotFound), tree
	}
	return true, "", tree
}

// ExtractDownstreamEPs 从下游出站记录中提取去重后的目标端点列表。
func ExtractDownstreamEPs(egressRecords []models.RpcRecord) []agentproto.DownstreamEndpoint {
	seen := make(map[string]bool)
	var out []agentproto.DownstreamEndpoint
	for _, eg := range egressRecords {
		if eg.DstAddr == "" {
			continue
		}
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(eg.DstAddr))
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		key := fmt.Sprintf("%s:%d", host, port)
		if !seen[key] {
			seen[key] = true
			out = append(out, agentproto.DownstreamEndpoint{IP: host, Port: uint16(port)})
		}
	}
	return out
}
