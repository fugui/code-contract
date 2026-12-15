package diff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/models"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/gorm"
)

var ErrReplayContract = errors.New("目标契约缺失或与报文不兼容")

// ForAgent 复制调度器并持有不可变解码器。常驻调度器不缓存任务结果或旧描述集。
func (s *ReplayScheduler) ForAgent(ctx context.Context, agent *models.Agent, requested uint) (*ReplayScheduler, error) {
	db := s.db.WithContext(ctx)
	if agent == nil {
		return nil, ErrForbiddenPrivateAgent
	}
	if ref := s.dec.FrozenVersion(agent.ProductID); ref.VersionID != 0 {
		if agent.ID != s.targetAgent || requested != 0 && requested != ref.VersionID {
			return nil, models.ErrVersionConflict
		}
		return s, nil
	}
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		return nil, err
	}
	if !ready {
		if requested != 0 {
			return nil, models.ErrVersionConflict
		}
		return s, nil
	}
	v, err := decoder.AgentVersion(db, *agent, requested)
	if err != nil {
		return nil, err
	}
	return s.freezeForAgent(db, agent, v)
}

// ForGate 复用门禁入口已确定的默认版本，避免等候期间切换默认后改用另一池。
func (s *ReplayScheduler) ForGate(ctx context.Context, agent *models.Agent, v models.ProductVersion) (*ReplayScheduler, error) {
	if agent == nil || agent.Scope != models.ScopeShared || agent.ProductID != v.ProductID || v.ID == 0 || v.Status != models.VersionActive ||
		(agent.BoundVersionID == nil && !v.IsDefault) || (agent.BoundVersionID != nil && *agent.BoundVersionID != v.ID) {
		return nil, fmt.Errorf("所选版本与目标 Agent 不一致: %w", models.ErrVersionConflict)
	}
	pinned, err := s.freezeForAgent(s.db.WithContext(ctx), agent, v)
	if err == nil && pinned.TaskContract(agent.ProductID).Fingerprint != v.ActiveFingerprint {
		return nil, fmt.Errorf("门禁启动期间发生发布，请重试: %w", models.ErrVersionConflict)
	}
	return pinned, err
}

func (s *ReplayScheduler) freezeForAgent(db *gorm.DB, agent *models.Agent, v models.ProductVersion) (*ReplayScheduler, error) {
	frozen, err := decoder.LoadVersion(db, agent.ProductID, v.ID)
	if err != nil {
		return nil, err
	}
	if frozen.Snapshot(agent.ProductID).Fingerprint == "" {
		return nil, fmt.Errorf("%w: 目标版本尚未发布", ErrReplayContract)
	}
	copy := *s
	copy.dec = frozen
	copy.targetAgent = agent.ID
	if agent.BoundVersionID != nil {
		copy.boundVersion = *agent.BoundVersionID
	}
	return &copy, nil
}

func (s *ReplayScheduler) TaskContract(pid uint) models.ContractSnapshot {
	return s.dec.FrozenVersion(pid)
}

func (s *ReplayScheduler) createReplay(ctx context.Context, t *models.ReplayTask) error {
	db := s.db.WithContext(ctx)
	ref := s.TaskContract(t.ProductID)
	if ref.VersionID == 0 {
		return db.Create(t).Error
	}
	t.VersionID, t.DecoderFingerprint = ref.VersionID, ref.Fingerprint
	return models.WithProductLock(db, t.ProductID, func(tx *gorm.DB) error {
		if _, err := models.ResolveProductVersion(tx, t.ProductID, t.VersionID, true); err != nil {
			return err
		}
		return tx.Create(t).Error
	})
}

// 等待租约时绑定可能变化。核对显式绑定，不重复解析已经固定的默认版本。
func (s *ReplayScheduler) verifyLease(ctx context.Context, t *models.ReplayTask) error {
	if t.VersionID == 0 {
		return nil
	}
	var n int64
	err := s.db.WithContext(ctx).Model(&models.Agent{}).Where("id=? AND product_id=? AND lease_type=? AND lease_ref_id=? AND COALESCE(bound_version_id,0)=?", t.AgentID, t.ProductID, models.AgentLeaseReplay, t.ID, s.boundVersion).Count(&n).Error
	if err == nil && n == 1 {
		return nil
	}
	if err == nil {
		err = fmt.Errorf("等待租约期间目标 Agent 绑定发生变化: %w", models.ErrVersionConflict)
	}
	s.markTaskFailed(t.ID, err.Error())
	_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{t.AgentID}, models.AgentLeaseReplay, t.ID)
	return err
}

func hasUnknownFields(msg protoreflect.Message) bool {
	if len(msg.GetUnknown()) != 0 {
		return true
	}
	found := false
	msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			if fd.MapValue().Message() != nil {
				v.Map().Range(func(_ protoreflect.MapKey, x protoreflect.Value) bool {
					found = hasUnknownFields(x.Message())
					return !found
				})
			}
		case fd.IsList() && fd.Message() != nil:
			for i := 0; i < v.List().Len() && !found; i++ {
				found = hasUnknownFields(v.List().Get(i).Message())
			}
		case fd.Message() != nil:
			found = hasUnknownFields(v.Message())
		}
		return !found
	})
	return found
}

// 即使两侧字节相等，仍须校验方法与 Protobuf 字段，避免未知字段被静默丢弃。
func checkPacket(dec *decoder.Registry, pid uint, service, method string, raw []byte, request bool) error {
	if dec.FrozenVersion(pid).VersionID == 0 {
		return nil
	}
	op := dec.LookupOperationForProduct(pid, service, method)
	if op == nil || op.ReqDesc == nil || op.RspDesc == nil {
		return fmt.Errorf("%w: 未找到方法 %s.%s", ErrReplayContract, service, method)
	}
	frames, err := crosrpc.SplitFrames(raw)
	if err != nil || len(frames) == 0 || request && len(frames) != 1 {
		return fmt.Errorf("%w: %s.%s 报文不完整", ErrReplayContract, service, method)
	}
	var payload []byte
	for _, frame := range frames {
		p, e := crosrpc.ParsePacket(frame)
		if e != nil || p == nil || p.IsTruncated || p.PayloadOffset > len(frame) || request && p.Req == nil || !request && p.Rsp == nil {
			return fmt.Errorf("%w: %s.%s 帧类型或长度错误", ErrReplayContract, service, method)
		}
		if request && (p.Req.Operation != method || p.Req.ServiceName != service) {
			actual := dec.LookupOperationForProduct(pid, p.Req.ServiceName, p.Req.Operation)
			if actual == nil || actual.ReqDesc != op.ReqDesc || actual.RspDesc != op.RspDesc || p.Req.Operation != method {
				return fmt.Errorf("%w: 请求与目标方法不一致", ErrReplayContract)
			}
		}
		payload = append(payload, frame[p.PayloadOffset:]...)
	}
	desc := op.RspDesc
	if request {
		desc = op.ReqDesc
	}
	msg := dynamicpb.NewMessage(desc)
	if err := proto.Unmarshal(payload, msg); err != nil || hasUnknownFields(msg) {
		return fmt.Errorf("%w: %s 存在无法按目标契约解释的字段", ErrReplayContract, desc.FullName())
	}
	return nil
}

func (s *ReplayScheduler) validateBaseline(pid uint, svc, method string, req, rsp []byte, assertOnly bool) error {
	if err := checkPacket(s.dec, pid, svc, method, req, true); err != nil {
		return err
	}
	if !assertOnly && !isOnewayRequestFrame(req) {
		return checkPacket(s.dec, pid, svc, method, rsp, false)
	}
	return nil
}
func (s *ReplayScheduler) validateCases(pid uint, items []models.GoldenSuiteItem) error {
	if s.TaskContract(pid).VersionID == 0 {
		return nil
	}
	for _, item := range items {
		assertOnly := item.VerificationMode == models.VerificationModeAssertionOnly
		if err := s.validateBaseline(pid, item.ServiceName, item.Operation, item.RawReqPacket, item.RawRspPacket, assertOnly || item.ItemStatus == models.GoldenItemStatusDraft && len(item.RawRspPacket) == 0); err != nil {
			return err
		}
		if assertOnly {
			var rules []models.AssertionRule
			if json.Unmarshal(item.AssertionRulesJSON, &rules) != nil || ValidateAssertionRules(s.dec, pid, item.ServiceName, item.Operation, rules) != nil {
				return fmt.Errorf("%w: 用例 #%d 的断言不适用于目标版本", ErrReplayContract, item.ID)
			}
		}
	}
	return nil
}
