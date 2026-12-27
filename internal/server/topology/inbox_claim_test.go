package topology

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"code-contract/models"
)

func (e *inboxEnv) op(u *models.User, admin bool) Operator {
	return Operator{UserID: u.ID, IsAdmin: admin}
}

func TestClaimServices_RBAC_ModuleOwnerSucceeds_OtherOwner403_NormalUser403(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()

	mk := func(name string) models.ModuleService {
		s := e.newUnclaimedSvc(t, name)
		e.place(t, s.ID, e.proc1.ID, models.PlacementStatusActive)
		return s
	}
	sOwner, sSub, sAdmin, sOther := mk("rbac.v1.OwnerSvc"), mk("rbac.v1.SubSvc"), mk("rbac.v1.AdminSvc"), mk("rbac.v1.OtherSvc")

	// 普通用户（非 Module/Subsystem 负责人）403
	if _, err := ClaimServices(ctx, e.db, e.op(e.otherUser, false), []ClaimItem{{ServiceID: sOther.ID, ModuleID: uint64(e.modA.ID)}}); !errors.Is(err, ErrClaimForbidden) {
		t.Fatalf("普通用户认领期望 ErrClaimForbidden，实际: %v", err)
	}
	var reloaded models.ModuleService
	if err := e.db.First(&reloaded, sOther.ID).Error; err != nil || reloaded.IsClaimed() {
		t.Fatalf("越权认领不得改变服务归属: %+v err=%v", reloaded, err)
	}

	// Module 负责人认领本人模块 -> 成功，并回填 claimed_by/claimed_at
	res, err := ClaimServices(ctx, e.db, e.op(e.modOwner, false), []ClaimItem{{ServiceID: sOwner.ID, ModuleID: uint64(e.modA.ID)}})
	if err != nil {
		t.Fatalf("模块负责人认领失败: %v", err)
	}
	if res.ClaimedCount != 1 {
		t.Fatalf("ClaimedCount 期望 1，实际 %d", res.ClaimedCount)
	}
	reloaded = models.ModuleService{}
	_ = e.db.First(&reloaded, sOwner.ID).Error
	if !reloaded.IsClaimed() || reloaded.ModuleIDVal() != uint64(e.modA.ID) || reloaded.ClaimedBy != e.modOwner.ID || reloaded.ClaimedAt == nil {
		t.Fatalf("认领结果不符: %+v", reloaded)
	}

	// 他人模块：modOwner 尝试认领进 libMod（无 owner，属 subOwner 子系统）-> 403
	if _, err := ClaimServices(ctx, e.db, e.op(e.modOwner, false), []ClaimItem{{ServiceID: sSub.ID, ModuleID: uint64(e.libMod.ID)}}); !errors.Is(err, ErrClaimForbidden) {
		t.Fatalf("他人负责模块认领期望 ErrClaimForbidden，实际: %v", err)
	}

	// 混合批次：任一目标模块越权则整批 403 且零写入
	if _, err := ClaimServices(ctx, e.db, e.op(e.modOwner, false), []ClaimItem{
		{ServiceID: sSub.ID, ModuleID: uint64(e.modB.ID)},
		{ServiceID: sOther.ID, ModuleID: uint64(e.libMod.ID)},
	}); !errors.Is(err, ErrClaimForbidden) {
		t.Fatalf("混合批次期望 ErrClaimForbidden，实际: %v", err)
	}
	reloaded = models.ModuleService{}
	_ = e.db.First(&reloaded, sSub.ID).Error
	if reloaded.IsClaimed() {
		t.Fatalf("混合批次越权应整体回滚，sSub 不应被认领")
	}

	// Subsystem 负责人认领子系统下任意模块 -> 成功
	if _, err := ClaimServices(ctx, e.db, e.op(e.subOwner, false), []ClaimItem{{ServiceID: sSub.ID, ModuleID: uint64(e.modB.ID)}}); err != nil {
		t.Fatalf("子系统负责人认领失败: %v", err)
	}
	// 管理员 -> 成功
	if _, err := ClaimServices(ctx, e.db, e.op(e.adminUser, true), []ClaimItem{{ServiceID: sAdmin.ID, ModuleID: uint64(e.modA.ID)}}); err != nil {
		t.Fatalf("管理员认领失败: %v", err)
	}

	// 已认领服务再次认领 -> 冲突
	if _, err := ClaimServices(ctx, e.db, e.op(e.adminUser, true), []ClaimItem{{ServiceID: sAdmin.ID, ModuleID: uint64(e.modB.ID)}}); !errors.Is(err, ErrClaimAlreadyClaimed) {
		t.Fatalf("重复认领期望 ErrClaimAlreadyClaimed，实际: %v", err)
	}
	// 空批次 / 不存在
	if _, err := ClaimServices(ctx, e.db, e.op(e.adminUser, true), nil); !errors.Is(err, ErrClaimEmptyItems) {
		t.Fatalf("空批次期望 ErrClaimEmptyItems，实际: %v", err)
	}
	if _, err := ClaimServices(ctx, e.db, e.op(e.adminUser, true), []ClaimItem{{ServiceID: 99999999, ModuleID: uint64(e.modA.ID)}}); !errors.Is(err, ErrModuleServiceNotFound) {
		t.Fatalf("不存在服务期望 ErrModuleServiceNotFound，实际: %v", err)
	}
	if _, err := ClaimServices(ctx, e.db, e.op(e.adminUser, true), []ClaimItem{{ServiceID: sOther.ID, ModuleID: 99999999}}); !errors.Is(err, ErrModuleNotFound) {
		t.Fatalf("不存在模块期望 ErrModuleNotFound，实际: %v", err)
	}
}

func TestClaimServices_InvariantI4_PlacementMismatch422_BackfillsModuleProc(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)

	// 1. 多宿主（ap1 + ap2 均 ACTIVE）-> 422
	multi := e.newUnclaimedSvc(t, "i4.v1.MultiHost")
	e.place(t, multi.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, multi.ID, e.proc2.ID, models.PlacementStatusActive)
	_, err := ClaimServices(ctx, e.db, admin, []ClaimItem{{ServiceID: multi.ID, ModuleID: uint64(e.modA.ID)}})
	var mismatch *ClaimPlacementMismatchError
	if !errors.As(err, &mismatch) || mismatch.Code != "CLAIM_PLACEMENT_MISMATCH" {
		t.Fatalf("多宿主认领期望 CLAIM_PLACEMENT_MISMATCH，实际: %v", err)
	}
	var bindCnt int64
	e.db.Model(&models.ModuleProcessBinding{}).Where("module_element_id = ?", e.modA.ID).Count(&bindCnt)
	if bindCnt != 0 {
		t.Fatalf("422 失败不得回填 ModuleProcessBinding，实际: %d", bindCnt)
	}

	// 2. 单宿主 ap1，但目标模块 modC 已绑 ap2 -> 422
	s1 := e.newUnclaimedSvc(t, "i4.v1.SingleAp1")
	e.place(t, s1.ID, e.proc1.ID, models.PlacementStatusActive)
	if _, err := ClaimServices(ctx, e.db, admin, []ClaimItem{{ServiceID: s1.ID, ModuleID: uint64(e.modC.ID)}}); !errors.As(err, &mismatch) {
		t.Fatalf("模块已绑他进程期望 422，实际: %v", err)
	}

	// 3. 单宿主 ap1 + modB 未绑 -> 成功并回填 modB -> ap1 的 ModuleProcessBinding
	res, err := ClaimServices(ctx, e.db, admin, []ClaimItem{{ServiceID: s1.ID, ModuleID: uint64(e.modB.ID)}})
	if err != nil {
		t.Fatalf("单宿主认领失败: %v", err)
	}
	if res.AttributionJobID == nil {
		t.Fatalf("认领成功后应自动入队 REATTRIBUTE 作业")
	}
	var job models.AttributionJob
	if err := e.db.First(&job, *res.AttributionJobID).Error; err != nil {
		t.Fatalf("读取归因作业失败: %v", err)
	}
	if job.JobType != models.AttrJobTypeReattribute || job.Status != models.AttrJobStatusPending || job.CreatedBy != e.adminUser.ID {
		t.Fatalf("归因作业字段不符: %+v", job)
	}
	var scope struct {
		ServiceNames []string `json:"service_names"`
	}
	_ = json.Unmarshal(job.ScopeJSON, &scope)
	if len(scope.ServiceNames) != 1 || scope.ServiceNames[0] != "i4.v1.SingleAp1" {
		t.Fatalf("作业 scope_json.service_names 不符: %s", string(job.ScopeJSON))
	}
	var modBBindings []models.ModuleProcessBinding
	_ = e.db.Where("module_element_id = ?", e.modB.ID).Find(&modBBindings).Error
	if len(modBBindings) != 1 || modBBindings[0].ArchProcessID != e.ap1.ID {
		t.Fatalf("认领应同事务回填 modB -> ap1 绑定，实际: %+v", modBBindings)
	}

	// 4. 1 进程 : N 模块：同进程 ap1 的另一个服务认领进另一个模块 modA（均无返工）
	s2 := e.newUnclaimedSvc(t, "i4.v1.SingleAp1Other")
	e.place(t, s2.ID, e.proc1.ID, models.PlacementStatusActive)
	if _, err := ClaimServices(ctx, e.db, admin, []ClaimItem{
		{ServiceID: s2.ID, ModuleID: uint64(e.modA.ID)},
	}); err != nil {
		t.Fatalf("同进程服务认领进另一模块失败: %v", err)
	}
	var apMods int64
	e.db.Model(&models.ModuleProcessBinding{}).Where("arch_process_id = ?", e.ap1.ID).Count(&apMods)
	if apMods != 2 {
		t.Fatalf("ap1 应承载 2 个业务模块，实际 %d", apMods)
	}

	// 5. 批次内跨进程：同一模块先后认领 ap1 与 ap2 服务 -> 后者 422，整批回滚
	s3 := e.newUnclaimedSvc(t, "i4.v1.BatchAp1")
	e.place(t, s3.ID, e.proc1.ID, models.PlacementStatusActive)
	s4 := e.newUnclaimedSvc(t, "i4.v1.BatchAp2")
	e.place(t, s4.ID, e.proc2.ID, models.PlacementStatusActive)
	if _, err := ClaimServices(ctx, e.db, admin, []ClaimItem{
		{ServiceID: s3.ID, ModuleID: uint64(e.modB.ID)},
		{ServiceID: s4.ID, ModuleID: uint64(e.modB.ID)},
	}); !errors.As(err, &mismatch) {
		t.Fatalf("同模块跨进程批次期望 422，实际: %v", err)
	}
	var r3 models.ModuleService
	_ = e.db.First(&r3, s3.ID).Error
	if r3.IsClaimed() {
		t.Fatalf("批次失败应整体回滚")
	}

	// 6. 仅 PRIVATE / STALE 放置不计入权威环境：ap1 ACTIVE(SHARED) + PRIVATE 放置在 apPriv + ap2 STALE -> 仍可认领
	s5 := e.newUnclaimedSvc(t, "i4.v1.PrivNoise")
	e.place(t, s5.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, s5.ID, e.procPriv.ID, models.PlacementStatusActive)
	e.place(t, s5.ID, e.proc2.ID, models.PlacementStatusStale)
	if _, err := ClaimServices(ctx, e.db, admin, []ClaimItem{{ServiceID: s5.ID, ModuleID: uint64(e.modB.ID)}}); err != nil {
		t.Fatalf("PRIVATE/STALE 放置不应阻断认领: %v", err)
	}
}

func TestSplitMultiImpl_MigratesPlacementsAndDeletesUnclaimedIdentity(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)

	svc := e.newUnclaimedSvc(t, "split.v1.SyncService")
	e.place(t, svc.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, svc.ID, e.proc2.ID, models.PlacementStatusActive)

	// 非 CONTRACT_LIB 定义方 -> 409
	if _, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc.ID, DefinerModuleID: uint64(e.modA.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "a"}, {ArchProcessID: e.ap2.ID, ModuleID: uint64(e.modC.ID), ImplKey: "c"}},
	}); !errors.Is(err, ErrDefinerNotContractLib) {
		t.Fatalf("非接口库定义方期望 ErrDefinerNotContractLib，实际: %v", err)
	}
	// 实现少于 2 个 / 进程重复 / 未覆盖权威进程 -> 400 类错误
	if _, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc.ID, DefinerModuleID: uint64(e.libMod.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "a"}},
	}); !errors.Is(err, ErrSplitInvalidInput) {
		t.Fatalf("单实现期望 ErrSplitInvalidInput，实际: %v", err)
	}
	if _, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc.ID, DefinerModuleID: uint64(e.libMod.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "a"}, {ArchProcessID: e.ap1.ID, ModuleID: uint64(e.modB.ID), ImplKey: "b"}},
	}); !errors.Is(err, ErrSplitInvalidInput) {
		t.Fatalf("同进程重复实现期望 ErrSplitInvalidInput，实际: %v", err)
	}
	// 目标模块已绑他进程 -> 422 CLAIM_PLACEMENT_MISMATCH（modC 绑 ap2，却分配给 ap1）
	var mismatch *ClaimPlacementMismatchError
	if _, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc.ID, DefinerModuleID: uint64(e.libMod.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(e.modC.ID), ImplKey: "c"}, {ArchProcessID: e.ap2.ID, ModuleID: uint64(e.modA.ID), ImplKey: "a"}},
	}); !errors.As(err, &mismatch) {
		t.Fatalf("模块进程不一致期望 422，实际: %v", err)
	}
	// 失败不得有任何落库
	var cnt int64
	e.db.Model(&models.ServiceContract{}).Count(&cnt)
	if cnt != 0 {
		t.Fatalf("校验失败不得创建契约，实际 %d", cnt)
	}

	// 成功拆分：ap1 -> modA(impl a)，ap2 -> modC(impl c)
	res, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc.ID, DefinerModuleID: uint64(e.libMod.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "a"}, {ArchProcessID: e.ap2.ID, ModuleID: uint64(e.modC.ID), ImplKey: "c"}},
	})
	if err != nil {
		t.Fatalf("SplitMultiImpl 失败: %v", err)
	}
	if res.Contract == nil || res.Contract.ServiceName != "split.v1.SyncService" || res.Contract.DefinerElementID != e.libMod.ID {
		t.Fatalf("契约不符: %+v", res.Contract)
	}
	if len(res.Implementations) != 2 || res.AttributionJobID == nil {
		t.Fatalf("应生成 2 条实现行并入队归因作业: %+v", res)
	}
	for _, impl := range res.Implementations {
		if impl.ContractID == nil || *impl.ContractID != res.Contract.ID || impl.IsCustomServiceName || impl.ServiceName != "split.v1.SyncService" || !impl.IsClaimed() {
			t.Fatalf("实现行字段不符: %+v", impl)
		}
		var pls []models.ServicePlacement
		e.db.Where("module_service_id = ?", impl.ID).Find(&pls)
		if len(pls) != 1 {
			t.Fatalf("每个实现应迁入 1 条放置，实际 %d", len(pls))
		}
		var binds []models.ModuleProcessBinding
		_ = e.db.Where("module_element_id = ?", impl.ModuleElementIDVal()).Find(&binds).Error
		matchedBind := false
		for _, b := range binds {
			if b.ArchProcessID == pls[0].ArchProcessID {
				matchedBind = true
			}
		}
		if !matchedBind {
			t.Fatalf("放置进程应与实现模块进程绑定一致: pl=%d binds=%+v", pls[0].ArchProcessID, binds)
		}
	}
	// 原未认领身份行已删除，且无放置丢失
	var remain int64
	e.db.Model(&models.ModuleService{}).Where("id = ?", svc.ID).Count(&remain)
	if remain != 0 {
		t.Fatalf("原未认领身份行应被删除")
	}
	e.db.Model(&models.ServicePlacement{}).Count(&remain)
	if remain != 2 {
		t.Fatalf("放置总数应保持 2（零丢失），实际 %d", remain)
	}
	var modABinds []models.ModuleProcessBinding
	_ = e.db.Where("module_element_id = ?", e.modA.ID).Find(&modABinds).Error
	if len(modABinds) != 1 || modABinds[0].ArchProcessID != e.ap1.ID {
		t.Fatalf("modA 应被回填 ap1 绑定，实际: %+v", modABinds)
	}

	// 残留非权威放置（PRIVATE）时保留未认领身份
	svc2 := e.newUnclaimedSvc(t, "split.v1.KeepIdentity")
	e.place(t, svc2.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, svc2.ID, e.proc2.ID, models.PlacementStatusActive)
	e.place(t, svc2.ID, e.procPriv.ID, models.PlacementStatusActive)
	modD := models.PlatformArchElement{Identifier: "M32_MOD_D", NameCn: "模块D", NameEn: "M32_MOD_D", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID)}
	modE := models.PlatformArchElement{Identifier: "M32_MOD_E", NameCn: "模块E", NameEn: "M32_MOD_E", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID)}
	mustCreate(t, e.db, &modD)
	mustCreate(t, e.db, &modE)
	if _, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc2.ID, DefinerModuleID: uint64(e.libMod.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(modD.ID), ImplKey: "d"}, {ArchProcessID: e.ap2.ID, ModuleID: uint64(modE.ID), ImplKey: "e"}},
	}); err != nil {
		t.Fatalf("存在残留私有放置的拆分失败: %v", err)
	}
	e.db.Model(&models.ModuleService{}).Where("id = ?", svc2.ID).Count(&remain)
	if remain != 1 {
		t.Fatalf("残留 PRIVATE 放置时应保留未认领身份行")
	}

	// 权威进程未被覆盖 -> 400
	svc3 := e.newUnclaimedSvc(t, "split.v1.Uncovered")
	e.place(t, svc3.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, svc3.ID, e.proc2.ID, models.PlacementStatusActive)
	if _, err := SplitMultiImpl(ctx, e.db, admin, SplitMultiImplInput{
		SourceServiceID: svc3.ID, DefinerModuleID: uint64(e.libMod.ID),
		Implementations: []SplitImplInput{{ArchProcessID: e.ap1.ID, ModuleID: uint64(modD.ID), ImplKey: "d"}, {ArchProcessID: 987654, ModuleID: uint64(modE.ID), ImplKey: "e"}},
	}); !errors.Is(err, ErrSplitInvalidInput) {
		t.Fatalf("未覆盖权威进程期望 ErrSplitInvalidInput，实际: %v", err)
	}
}

func TestUnclaim_InvariantI6_DepReferenced409_AndI7Merge(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)

	// I6：被 ModuleDependency 引用 -> 409
	provSvc := e.newClaimedSvc(t, "unc.v1.Referenced", e.modA.ID)
	e.place(t, provSvc.ID, e.proc1.ID, models.PlacementStatusActive)
	dep := models.ModuleDependency{ProductID: e.product.ID, ConsumerElementID: e.modC.ID, ServiceID: &provSvc.ID, ProviderElementID: models.UintPtr(e.modA.ID)}
	mustCreate(t, e.db, &dep)

	_, err := UnclaimService(ctx, e.db, admin, provSvc.ID)
	var depErr *DependencyReferencedError
	if !errors.As(err, &depErr) || depErr.Code != "DEPENDENCY_REFERENCED" || len(depErr.ReferencingModules) != 1 || depErr.ReferencingModules[0].ModuleID != uint64(e.modC.ID) {
		t.Fatalf("I6 期望 DependencyReferencedError 列出消费模块，实际: %v", err)
	}

	// RBAC：非负责人 403；负责人 OK（先移除依赖）
	if err := e.db.Delete(&dep).Error; err != nil {
		t.Fatalf("删除依赖失败: %v", err)
	}
	if _, err := UnclaimService(ctx, e.db, e.op(e.otherUser, false), provSvc.ID); !errors.Is(err, ErrClaimForbidden) {
		t.Fatalf("非负责人取消认领期望 ErrClaimForbidden，实际: %v", err)
	}

	// I7 原地回退：存在放置 -> 清空归属，source=MIGRATED
	res, err := UnclaimService(ctx, e.db, e.op(e.modOwner, false), provSvc.ID)
	if err != nil {
		t.Fatalf("取消认领失败: %v", err)
	}
	if res.Action != UnclaimActionUnclaimed || res.ServiceID != provSvc.ID {
		t.Fatalf("期望 UNCLAIMED，实际: %+v", res)
	}
	var back models.ModuleService
	_ = e.db.First(&back, provSvc.ID).Error
	if back.IsClaimed() || back.ContractID != nil || back.ImplKey != "" || back.Source != models.ServiceSourceMigrated || back.ClaimedAt != nil || back.ClaimedBy != 0 {
		t.Fatalf("I7 回退字段不符: %+v", back)
	}
	if !back.ClaimLocked || back.AutoClaimed {
		t.Fatalf("Unclaim 后必须置 claim_locked=true 且 auto_claimed=false: %+v", back)
	}

	// I7 合并：MULTI_IMPL 实现行回退时，已存在同名未认领身份 -> 放置并入既有行，回退行删除并置 claim_locked=true
	contract := models.ServiceContract{ProductID: e.product.ID, ServiceName: "unc.v1.MultiSvc", DefinerElementID: e.libMod.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	mustCreate(t, e.db, &contract)
	impl := models.ModuleService{ProductID: e.product.ID, ModuleElementID: models.UintPtr(e.modB.ID), ContractID: &contract.ID, ImplKey: "b", ServiceName: "unc.v1.MultiSvc", Source: models.ServiceSourceCSGDiscovered}
	mustCreate(t, e.db, &impl)
	e.place(t, impl.ID, e.proc1.ID, models.PlacementStatusActive)
	existing := e.newUnclaimedSvc(t, "unc.v1.MultiSvc")
	e.place(t, existing.ID, e.proc2.ID, models.PlacementStatusActive)

	res, err = UnclaimService(ctx, e.db, admin, impl.ID)
	if err != nil {
		t.Fatalf("合并取消认领失败: %v", err)
	}
	if res.Action != UnclaimActionMerged || res.ServiceID != existing.ID {
		t.Fatalf("期望 MERGED 到既有身份 %d，实际: %+v", existing.ID, res)
	}
	var existingAfter models.ModuleService
	_ = e.db.First(&existingAfter, existing.ID).Error
	if !existingAfter.ClaimLocked || existingAfter.AutoClaimed {
		t.Fatalf("合并取消认领后既有身份必须置 claim_locked=true: %+v", existingAfter)
	}
	var plCnt, implCnt int64
	e.db.Model(&models.ServicePlacement{}).Where("module_service_id = ?", existing.ID).Count(&plCnt)
	e.db.Model(&models.ModuleService{}).Where("id = ?", impl.ID).Count(&implCnt)
	if plCnt != 2 || implCnt != 0 {
		t.Fatalf("合并后既有身份应持有 2 条放置且回退行删除: pl=%d impl=%d", plCnt, implCnt)
	}

	// 无放置纯手工服务 -> DELETED
	manual := e.newClaimedSvc(t, "unc.v1.ManualOnly", e.modA.ID)
	res, err = UnclaimService(ctx, e.db, admin, manual.ID)
	if err != nil || res.Action != UnclaimActionDeleted {
		t.Fatalf("期望 DELETED，实际: %+v err=%v", res, err)
	}
	// 未认领服务再取消 -> 冲突；不存在 -> 404
	if _, err := UnclaimService(ctx, e.db, admin, existing.ID); !errors.Is(err, ErrUnclaimNotClaimed) {
		t.Fatalf("未认领服务取消期望 ErrUnclaimNotClaimed，实际: %v", err)
	}
	if _, err := UnclaimService(ctx, e.db, admin, 99999999); !errors.Is(err, ErrModuleServiceNotFound) {
		t.Fatalf("不存在服务期望 ErrModuleServiceNotFound，实际: %v", err)
	}
}

func TestClaimServices_InboxGroupsUnclaimedMultiHostDrift_OnlySharedAuthority(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()

	// 未认领单宿主 (ap1)
	u1 := e.newUnclaimedSvc(t, "inbox.v1.Single")
	e.place(t, u1.ID, e.proc1.ID, models.PlacementStatusActive)
	// 多宿主 (ap1 + ap2)
	m1 := e.newUnclaimedSvc(t, "inbox.v1.Multi")
	e.place(t, m1.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, m1.ID, e.proc2.ID, models.PlacementStatusActive)
	// 仅 PRIVATE 放置：绝不出现
	pv := e.newUnclaimedSvc(t, "inbox.v1.PrivOnly")
	e.place(t, pv.ID, e.procPriv.ID, models.PlacementStatusActive)
	// STALE 放置：不出现
	st := e.newUnclaimedSvc(t, "inbox.v1.StaleOnly")
	e.place(t, st.ID, e.proc1.ID, models.PlacementStatusStale)
	// 放置漂移：已认领 modC(ap2)，但 ACTIVE 放置在 ap1
	dr := e.newClaimedSvc(t, "inbox.v1.Drift", e.modC.ID)
	e.place(t, dr.ID, e.proc1.ID, models.PlacementStatusActive)

	resp, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Page: 1, PageSize: 50})
	if err != nil {
		t.Fatalf("BuildArchInbox 失败: %v", err)
	}
	if resp.Summary.UnclaimedCount != 1 || resp.Summary.MultiHostCount != 1 || resp.Summary.PlacementDriftCount != 1 {
		t.Fatalf("summary 不符: %+v", resp.Summary)
	}
	if resp.Summary.TotalPending != resp.Summary.UnclaimedCount+resp.Summary.MultiHostCount+resp.Summary.PlacementDriftCount+resp.Summary.DepSuggestionCount {
		t.Fatalf("total_pending 应为各项之和: %+v", resp.Summary)
	}
	names := map[string][]string{} // ap code -> "kind:name"
	for _, g := range resp.ProcessGroups {
		for _, it := range g.Items {
			names[g.ArchProcessCode] = append(names[g.ArchProcessCode], it.Kind+":"+it.ServiceName)
			if it.ServiceName == "inbox.v1.PrivOnly" || it.ServiceName == "inbox.v1.StaleOnly" {
				t.Fatalf("PRIVATE/STALE 服务不得出现在收件箱: %+v", it)
			}
			for _, pl := range it.Placements {
				if pl.AgentName == e.privAgent.Name {
					t.Fatalf("PRIVATE 环境放置不得披露")
				}
			}
		}
	}
	// ap1 组：Single、Multi、Drift；ap2 组：Multi
	if len(names["ap-m32-1"]) != 3 || len(names["ap-m32-2"]) != 1 {
		t.Fatalf("分组不符: %+v", names)
	}

	// kind 过滤 + arch_process_id 过滤 + search
	multiOnly, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Kind: InboxKindMultiHost, Page: 1, PageSize: 50})
	if err != nil || len(multiOnly.ProcessGroups) != 2 {
		t.Fatalf("MULTI_HOST 过滤应覆盖 2 个进程分组: %+v err=%v", multiOnly, err)
	}
	ap2Only, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, ArchProcessID: e.ap2.ID, Page: 1, PageSize: 50})
	if err != nil || len(ap2Only.ProcessGroups) != 1 || ap2Only.ProcessGroups[0].ArchProcessCode != "ap-m32-2" {
		t.Fatalf("arch_process_id 过滤不符: %+v err=%v", ap2Only, err)
	}
	searched, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Search: "single", Page: 1, PageSize: 50})
	if err != nil || len(searched.ProcessGroups) != 1 || len(searched.ProcessGroups[0].Items) != 1 {
		t.Fatalf("search 过滤不符: %+v err=%v", searched, err)
	}
	// 分页：按进程分组分页
	page2, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Page: 2, PageSize: 1})
	if err != nil || page2.Total != 2 || len(page2.ProcessGroups) != 1 || page2.ProcessGroups[0].ArchProcessCode != "ap-m32-2" {
		t.Fatalf("分页不符: %+v err=%v", page2, err)
	}
}

func TestBuildArchInbox_ContractInstanceGroups_AndPrivateIsolation(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()

	mkProtoSvc := func(name, protoName string, procID uint64) models.ModuleService {
		svc := models.ModuleService{
			ProductID:        e.product.ID,
			ServiceName:      name,
			ProtoServiceName: protoName,
			Source:           models.ServiceSourceCSGDiscovered,
			DiffIgnorePaths:  []byte("[]"),
		}
		mustCreate(t, e.db, &svc)
		e.place(t, svc.ID, procID, models.PlacementStatusActive)
		return svc
	}

	s1 := mkProtoSvc("demo.account.AccountService-LocalAccountService", "demo.account.AccountService", e.proc1.ID)
	s2 := mkProtoSvc("demo.account.AccountService-RemoteAccountService", "demo.account.AccountService", e.proc2.ID)
	// 仅私有环境放置的同契约多实例不得出现在收件箱聚合卡片中
	_ = mkProtoSvc("demo.priv.SecretService-A", "demo.priv.SecretService", e.procPriv.ID)
	_ = mkProtoSvc("demo.priv.SecretService-B", "demo.priv.SecretService", e.procPriv.ID)

	resp, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Page: 1, PageSize: 25})
	if err != nil {
		t.Fatalf("BuildArchInbox 失败: %v", err)
	}
	if resp.Summary.MultiInstanceCount != 1 {
		t.Fatalf("MultiInstanceCount 期望 1，实际 %d", resp.Summary.MultiInstanceCount)
	}
	expectedTotal := resp.Summary.UnclaimedCount + resp.Summary.MultiHostCount + resp.Summary.PlacementDriftCount + resp.Summary.DepSuggestionCount + resp.Summary.MultiInstanceCount
	if resp.Summary.TotalPending != expectedTotal {
		t.Fatalf("TotalPending 期望包含 MultiInstanceCount (%d)，实际 %d", expectedTotal, resp.Summary.TotalPending)
	}
	if len(resp.ContractInstanceGroups) != 1 {
		t.Fatalf("ContractInstanceGroups 期望 1，实际 %+v", resp.ContractInstanceGroups)
	}
	cg := resp.ContractInstanceGroups[0]
	if cg.ProtoServiceName != "demo.account.AccountService" || cg.UnboundCount != 2 || len(cg.Instances) != 2 {
		t.Fatalf("聚合卡片不符: %+v", cg)
	}
	if cg.Instances[0].ServiceID != s1.ID || cg.Instances[0].InstanceName != "LocalAccountService" || cg.Instances[0].SuggestedImplKey != "LocalAccountService" {
		t.Fatalf("实例 0 拆解不符: %+v", cg.Instances[0])
	}
	if cg.Instances[1].ServiceID != s2.ID || cg.Instances[1].InstanceName != "RemoteAccountService" {
		t.Fatalf("实例 1 拆解不符: %+v", cg.Instances[1])
	}

	// 验证 InboxServiceItemDTO 也携带结构化分层字段
	foundLayered := false
	for _, g := range resp.ProcessGroups {
		for _, it := range g.Items {
			if it.ServiceID == s1.ID {
				foundLayered = true
				if it.BaseServiceName != "demo.account.AccountService" || it.InstanceName != "LocalAccountService" || it.IsDefaultInstance {
					t.Fatalf("InboxServiceItemDTO 分层字段不符: %+v", it)
				}
			}
		}
	}
	if !foundLayered {
		t.Fatalf("未在 ProcessGroups 中找到 s1")
	}

	// 按 Kind 与 Search 过滤
	filtered, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Kind: InboxKindMultiInstanceContract, Search: "remote", Page: 1, PageSize: 25})
	if err != nil || len(filtered.ContractInstanceGroups) != 1 {
		t.Fatalf("MULTI_INSTANCE_CONTRACT + search 过滤失败: err=%v groups=%+v", err, filtered.ContractInstanceGroups)
	}
	miss, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Kind: InboxKindMultiInstanceContract, ArchProcessID: 999999, Page: 1, PageSize: 25})
	if err != nil || len(miss.ContractInstanceGroups) != 0 {
		t.Fatalf("arch_process_id 不匹配时应为空: err=%v groups=%+v", err, miss.ContractInstanceGroups)
	}
}

func TestClaimMultiInstance_InvariantsAndDispatchUpgrade(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)
	nonAdmin := e.op(e.modOwner, false)

	mkProtoSvc := func(name, protoName string, procID uint64) models.ModuleService {
		svc := models.ModuleService{
			ProductID:        e.product.ID,
			ServiceName:      name,
			ProtoServiceName: protoName,
			Source:           models.ServiceSourceCSGDiscovered,
			DiffIgnorePaths:  []byte("[]"),
		}
		mustCreate(t, e.db, &svc)
		e.place(t, svc.ID, procID, models.PlacementStatusActive)
		return svc
	}

	// s1 在 ap1（未来由 modA 认领），s2 在 ap2（modC 已绑 ap2）
	s1 := mkProtoSvc("demo.pay.PayService-WeChat", "demo.pay.PayService", e.proc1.ID)
	s2 := mkProtoSvc("demo.pay.PayService-Alipay", "demo.pay.PayService", e.proc2.ID)
	// 模拟消费方模块 consumerMod 已绑定到单独物理进程 apExtra，避免自依赖/层冲突，且预先存在对 s1、s2 的两条直连依赖（用于验证转 DISPATCH 去重）
	apExtra := models.ArchProcess{ProductID: e.product.ID, GroupID: models.Uint64Ptr(e.pgrp.ID), Code: "ap-m32-extra", Name: "消费进程"}
	mustCreate(t, e.db, &apExtra)
	consumerMod := models.PlatformArchElement{Identifier: "mod-cons-mi", NameCn: "多实例消费模块", NameEn: "mod-cons-mi", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID)}
	mustCreate(t, e.db, &consumerMod)
	e.bindMod(t, consumerMod.ID, apExtra.ID)
	mustCreate(t, e.db, &models.ModuleDependency{ProductID: e.product.ID, ConsumerElementID: consumerMod.ID, ServiceID: &s1.ID, ProviderElementID: models.UintPtr(e.modA.ID)})
	mustCreate(t, e.db, &models.ModuleDependency{ProductID: e.product.ID, ConsumerElementID: consumerMod.ID, ServiceID: &s2.ID, ProviderElementID: models.UintPtr(e.modC.ID)})

	// 1. 非管理员 -> 403 ErrClaimForbidden
	if _, err := ClaimMultiInstance(ctx, e.db, nonAdmin, ClaimMultiInstanceInput{
		ProtoServiceName: "demo.pay.PayService",
		DefinerModuleID:  uint64(e.libMod.ID),
		Items:            []ClaimMultiInstanceItem{{ServiceID: s1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "wechat"}},
	}); !errors.Is(err, ErrClaimForbidden) {
		t.Fatalf("非管理员期望 ErrClaimForbidden，实际: %v", err)
	}

	// 2. Definer 非 CONTRACT_LIB -> ErrDefinerNotContractLib
	if _, err := ClaimMultiInstance(ctx, e.db, admin, ClaimMultiInstanceInput{
		ProtoServiceName: "demo.pay.PayService",
		DefinerModuleID:  uint64(e.modB.ID),
		Items:            []ClaimMultiInstanceItem{{ServiceID: s1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "wechat"}},
	}); !errors.Is(err, ErrDefinerNotContractLib) {
		t.Fatalf("非 LIB 定义方期望 ErrDefinerNotContractLib，实际: %v", err)
	}

	// 3. impl_key 重复 -> ErrDuplicateImplKey
	if _, err := ClaimMultiInstance(ctx, e.db, admin, ClaimMultiInstanceInput{
		ProtoServiceName: "demo.pay.PayService",
		DefinerModuleID:  uint64(e.libMod.ID),
		Items: []ClaimMultiInstanceItem{
			{ServiceID: s1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "same"},
			{ServiceID: s2.ID, ModuleID: uint64(e.modC.ID), ImplKey: "same"},
		},
	}); !errors.Is(err, ErrDuplicateImplKey) {
		t.Fatalf("重复 impl_key 期望 ErrDuplicateImplKey，实际: %v", err)
	}

	// 4. I4 进程不一致（s1 在 ap1，尝试认领到绑 ap2 的 modC）-> ClaimPlacementMismatchError
	if _, err := ClaimMultiInstance(ctx, e.db, admin, ClaimMultiInstanceInput{
		ProtoServiceName: "demo.pay.PayService",
		DefinerModuleID:  uint64(e.libMod.ID),
		Items:            []ClaimMultiInstanceItem{{ServiceID: s1.ID, ModuleID: uint64(e.modC.ID), ImplKey: "wechat"}},
	}); err == nil {
		t.Fatalf("I4 错配期望错误")
	} else {
		var mismatch *ClaimPlacementMismatchError
		if !errors.As(err, &mismatch) || mismatch.Code != "CLAIM_PLACEMENT_MISMATCH" {
			t.Fatalf("期望 ClaimPlacementMismatchError，实际: %T %v", err, err)
		}
	}

	// 5. 正常原位归并认领 + 历史直连依赖去重升级为 DISPATCH
	res, err := ClaimMultiInstance(ctx, e.db, admin, ClaimMultiInstanceInput{
		ProtoServiceName:            "demo.pay.PayService",
		DefinerModuleID:             uint64(e.libMod.ID),
		ConvertDependentsToDispatch: true,
		Items: []ClaimMultiInstanceItem{
			{ServiceID: s1.ID, ModuleID: uint64(e.modA.ID), ImplKey: "wechat"},
			{ServiceID: s2.ID, ModuleID: uint64(e.modC.ID), ImplKey: "alipay"},
		},
	})
	if err != nil {
		t.Fatalf("ClaimMultiInstance 失败: %v", err)
	}
	if res.Contract == nil || res.Contract.ServiceName != "demo.pay.PayService" || len(res.BoundServices) != 2 {
		t.Fatalf("返回结果不符: %+v", res)
	}
	if res.ConvertedDispatchDepCount != 1 {
		t.Fatalf("两条旧直连依赖应合并为 1 条 DISPATCH（ConvertedDispatchDepCount=1），实际: %d", res.ConvertedDispatchDepCount)
	}
	if res.AttributionJobID == nil || *res.AttributionJobID == 0 {
		t.Fatalf("应入队异步重归因任务")
	}

	// 原有 service_id 必须原位保留且 is_custom_service_name=true
	var dbS1, dbS2 models.ModuleService
	_ = e.db.First(&dbS1, s1.ID).Error
	_ = e.db.First(&dbS2, s2.ID).Error
	if dbS1.ID != s1.ID || dbS1.ContractID == nil || *dbS1.ContractID != res.Contract.ID || dbS1.ImplKey != "wechat" || !dbS1.IsCustomServiceName {
		t.Fatalf("s1 原位绑定字段异常: %+v", dbS1)
	}
	if dbS2.ID != s2.ID || dbS2.ContractID == nil || *dbS2.ContractID != res.Contract.ID || dbS2.ImplKey != "alipay" || !dbS2.IsCustomServiceName {
		t.Fatalf("s2 原位绑定字段异常: %+v", dbS2)
	}
	// consumerMod 应只剩 1 条 DISPATCH 依赖
	var deps []models.ModuleDependency
	_ = e.db.Where("consumer_element_id = ?", consumerMod.ID).Find(&deps).Error
	if len(deps) != 1 || deps[0].ContractID == nil || *deps[0].ContractID != res.Contract.ID || deps[0].ServiceID != nil {
		t.Fatalf("消费方依赖应升级为单条 DISPATCH: %+v", deps)
	}

	// 6. 第 3 个新实例上线时，收件箱仍因存在未绑定实例+已存在契约而出现聚合卡片，且可增量归并
	s3 := mkProtoSvc("demo.pay.PayService-UnionPay", "demo.pay.PayService", e.proc1.ID)
	inboxAfter, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Kind: InboxKindMultiInstanceContract, Page: 1, PageSize: 25})
	if err != nil || len(inboxAfter.ContractInstanceGroups) != 1 || inboxAfter.ContractInstanceGroups[0].ExistingContractID == nil || inboxAfter.ContractInstanceGroups[0].UnboundCount != 1 || inboxAfter.ContractInstanceGroups[0].BoundCount != 2 {
		t.Fatalf("增量新实例后聚合卡片不符: err=%v groups=%+v", err, inboxAfter.ContractInstanceGroups)
	}
	// 同一进程 ap1 上的另一模块 modB 也能归入 s3，因为 s3 使用独立运行期名 (is_custom_service_name=true) 豁免 A-09
	res3, err := ClaimMultiInstance(ctx, e.db, admin, ClaimMultiInstanceInput{
		ProtoServiceName: "demo.pay.PayService",
		DefinerModuleID:  uint64(e.libMod.ID),
		Items:            []ClaimMultiInstanceItem{{ServiceID: s3.ID, ModuleID: uint64(e.modB.ID), ImplKey: "unionpay"}},
	})
	if err != nil || res3.Contract.ID != res.Contract.ID {
		t.Fatalf("增量第 3 实例归并失败: %v %+v", err, res3)
	}
}

func TestExpandProtoToRuntimeServiceNames_ADR34(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()

	s1 := models.ModuleService{ProductID: e.product.ID, ServiceName: "demo.account.AccountService-Local", ProtoServiceName: "demo.account.AccountService", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: []byte("[]")}
	s2 := models.ModuleService{ProductID: e.product.ID, ServiceName: "demo.account.AccountService-Remote", ProtoServiceName: "demo.account.AccountService", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: []byte("[]")}
	mustCreate(t, e.db, &s1)
	mustCreate(t, e.db, &s2)

	expanded, err := ExpandProtoToRuntimeServiceNamesForProduct(ctx, e.db, 0, "demo.account.AccountService")
	if err != nil {
		t.Fatalf("ExpandProtoToRuntimeServiceNames 失败: %v", err)
	}
	if len(expanded) != 3 {
		t.Fatalf("期望展开为 3 项，实际: %+v", expanded)
	}

	// 按单实例精确名查询不应反向拉出兄弟实例
	single, err := ExpandProtoToRuntimeServiceNamesForProduct(ctx, e.db, 0, "demo.account.AccountService-Local")
	if err != nil {
		t.Fatalf("单实例展开失败: %v", err)
	}
	for _, n := range single {
		if n == "demo.account.AccountService-Remote" {
			t.Fatalf("单实例过滤不应拉入兄弟实例: %+v", single)
		}
	}
}

func TestClaimServices_DeveloperAndGroupOwnerCannotClaim(t *testing.T) {
	e := newInboxEnv(t)
	s := e.newUnclaimedSvc(t, "rbac.v1.Restricted")
	e.place(t, s.ID, e.proc1.ID, models.PlacementStatusActive)
	ids, err := json.Marshal([]uint{e.otherUser.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.Model(&e.modA).Update("related_developers", string(ids)).Error; err != nil {
		t.Fatal(err)
	}
	checkDenied := func() {
		t.Helper()
		_, err := ClaimServices(context.Background(), e.db, e.op(e.otherUser, false), []ClaimItem{{ServiceID: s.ID, ModuleID: uint64(e.modA.ID)}})
		if !errors.Is(err, ErrClaimForbidden) {
			t.Fatalf("非模块或子系统负责人应被拒绝，实际 %v", err)
		}
		var stored models.ModuleService
		if err := e.db.First(&stored, s.ID).Error; err != nil || stored.IsClaimed() {
			t.Fatalf("越权认领不得改变归属，实际 %+v，错误 %v", stored, err)
		}
	}
	checkDenied()
	if err := e.db.Model(&e.modA).Update("related_developers", "[]").Error; err != nil {
		t.Fatal(err)
	}
	if err := e.db.Model(&e.fg).Update("owner_id", e.otherUser.ID).Error; err != nil {
		t.Fatal(err)
	}
	checkDenied()
}
