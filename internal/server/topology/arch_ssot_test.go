package topology

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestBuildProductElementsTree_DirectModuleAndDetached(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	prod := models.PlatformArchElement{
		Identifier: "TREE_PROD",
		NameCn:     "树测试产品",
		NameEn:     "TREE_PROD",
		Type:       models.ArchElemTypeProduct,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod failed: %v", err)
	}
	sub := models.PlatformArchElement{
		Identifier: "TREE_SUB",
		NameCn:     "核心子系统",
		NameEn:     "TREE_SUB",
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   models.UintPtr(prod.ID),
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub failed: %v", err)
	}
	grp := models.PlatformArchElement{
		Identifier: "TREE_GRP",
		NameCn:     "交易组",
		NameEn:     "TREE_GRP",
		Type:       models.ArchElemTypeGroup,
		ParentID:   models.UintPtr(sub.ID),
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp failed: %v", err)
	}
	modGrouped := models.PlatformArchElement{
		Identifier: "MOD_GROUPED",
		NameCn:     "分组模块",
		NameEn:     "MOD_GROUPED",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(grp.ID),
	}
	modDirect := models.PlatformArchElement{
		Identifier: "MOD_DIRECT",
		NameCn:     "直挂模块",
		NameEn:     "MOD_DIRECT",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(sub.ID),
	}
	for _, m := range []*models.PlatformArchElement{&modGrouped, &modDirect} {
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("create module %s failed: %v", m.Identifier, err)
		}
	}

	// 插入一条已删除元素的 DETACHED Profile
	detachedProf := models.ArchProfile{
		ProductID:        prod.ID,
		ArchElementID:    999999,
		ElementType:      models.ArchElemTypeModule,
		LayerLevel:       20,
		ModuleKind:       models.ModuleKindBusiness,
		Status:           models.ArchProfileStatusDetached,
		DetachedReason:   models.DetachedReasonElementDeleted,
		CachedIdentifier: "MOD_DELETED",
		CachedName:       "已删除模块",
	}
	if err := db.Create(&detachedProf).Error; err != nil {
		t.Fatalf("create detached profile failed: %v", err)
	}

	tree, err := BuildProductElementsTree(db, prod.ID, "")
	if err != nil {
		t.Fatalf("BuildProductElementsTree failed: %v", err)
	}
	if tree.SubsystemCount != 1 || tree.ModuleCount != 2 || len(tree.Items) != 1 {
		t.Fatalf("unexpected tree counts: %+v", tree)
	}
	if len(tree.DetachedProfiles) != 1 || tree.DetachedProfiles[0].ArchElementID != 999999 {
		t.Fatalf("expected 1 detached profile 999999, got %+v", tree.DetachedProfiles)
	}

	subNode := tree.Items[0]
	var sawGrouped, sawDirect bool
	for _, ch := range subNode.Children {
		if ch.Type == models.ArchElemTypeGroup && ch.ID == grp.ID {
			for _, gch := range ch.Children {
				if gch.Type == models.ArchElemTypeModule && gch.ID == modGrouped.ID {
					sawGrouped = true
				}
			}
		}
		if ch.Type == models.ArchElemTypeModule && ch.ID == modDirect.ID && ch.SubsystemID == sub.ID {
			sawDirect = true
		}
	}
	if !sawGrouped || !sawDirect {
		t.Fatalf("expected both grouped (%v) and direct (%v) modules under subsystem", sawGrouped, sawDirect)
	}
}

func TestUpsertArchProfile_LayerAndContractLibGuards(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	tree, err := models.SeedTestProductTree(db, "PROF_GUARD", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree failed: %v", err)
	}
	modLow := tree.Module
	modHigh := models.PlatformArchElement{
		Identifier: "MOD_HIGH",
		NameCn:     "上层模块",
		NameEn:     "MOD_HIGH",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	modBound := models.PlatformArchElement{
		Identifier: "MOD_BOUND",
		NameCn:     "已绑进程模块",
		NameEn:     "MOD_BOUND",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	modProv := models.PlatformArchElement{
		Identifier: "MOD_PROV",
		NameCn:     "提供服务模块",
		NameEn:     "MOD_PROV",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	modDep := models.PlatformArchElement{
		Identifier: "MOD_DEP",
		NameCn:     "消费服务模块",
		NameEn:     "MOD_DEP",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	modLib := models.PlatformArchElement{
		Identifier: "MOD_LIB",
		NameCn:     "契约库模块",
		NameEn:     "MOD_LIB",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	for _, m := range []*models.PlatformArchElement{&modHigh, &modBound, &modProv, &modDep, &modLib} {
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("create %s failed: %v", m.Identifier, err)
		}
	}

	// 1. 分层守卫：modHigh(30) 依赖 modLow(10)，尝试将 modLow 升至 40 触发 ERR_LAYER_VIOLATION
	l30, l10, l40 := 30, 10, 40
	if _, err := UpsertArchProfile(db, tree.Product.ID, modHigh.ID, UpsertArchProfileInput{LayerLevel: &l30, OperatorID: 1}); err != nil {
		t.Fatalf("set modHigh layer 30 failed: %v", err)
	}
	if _, err := UpsertArchProfile(db, tree.Product.ID, modLow.ID, UpsertArchProfileInput{LayerLevel: &l10, OperatorID: 1}); err != nil {
		t.Fatalf("set modLow layer 10 failed: %v", err)
	}
	svcLow := models.ModuleService{
		ProductID:       tree.Product.ID,
		ModuleElementID: models.UintPtr(modLow.ID),
		ServiceName:     "guard.v1.LowSvc",
		CreatedBy:       1,
	}
	if err := db.Create(&svcLow).Error; err != nil {
		t.Fatalf("create svcLow failed: %v", err)
	}
	if err := db.Create(&models.ModuleDependency{
		ProductID:         tree.Product.ID,
		ConsumerElementID: modHigh.ID,
		ServiceID:         &svcLow.ID,
		ProviderElementID: models.UintPtr(modLow.ID),
		CreatedBy:         1,
	}).Error; err != nil {
		t.Fatalf("create dep failed: %v", err)
	}

	if _, err := UpsertArchProfile(db, tree.Product.ID, modLow.ID, UpsertArchProfileInput{LayerLevel: &l40, OperatorID: 1}); err == nil {
		t.Fatalf("expected layer violation error when setting modLow layer to 40")
	}

	// 2. CONTRACT_LIB 阻断校验：已绑进程 / 已提供服务 / 已声明依赖
	kindLib := models.ModuleKindContractLib
	kindBiz := models.ModuleKindBusiness

	pgrp := models.ArchProcessGroup{ProductID: tree.Product.ID, Code: "PG_G", Name: "PG"}
	_ = db.Create(&pgrp).Error
	ap := models.ArchProcess{ProductID: tree.Product.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "proc-g", Name: "ProcG"}
	_ = db.Create(&ap).Error
	_ = db.Create(&models.ModuleProcessBinding{
		ProductID:       tree.Product.ID,
		ModuleElementID: modBound.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   models.BindingSourceManual,
	}).Error
	if _, err := UpsertArchProfile(db, tree.Product.ID, modBound.ID, UpsertArchProfileInput{ModuleKind: &kindLib}); !errors.Is(err, ErrContractLibNoProcess) {
		t.Fatalf("expected ErrContractLibNoProcess, got %v", err)
	}

	svcProv := models.ModuleService{
		ProductID:       tree.Product.ID,
		ModuleElementID: models.UintPtr(modProv.ID),
		ServiceName:     "guard.v1.ProvSvc",
		CreatedBy:       1,
	}
	_ = db.Create(&svcProv).Error
	if _, err := UpsertArchProfile(db, tree.Product.ID, modProv.ID, UpsertArchProfileInput{ModuleKind: &kindLib}); !errors.Is(err, ErrContractLibNoProvide) {
		t.Fatalf("expected ErrContractLibNoProvide, got %v", err)
	}

	_ = db.Create(&models.ModuleDependency{
		ProductID:         tree.Product.ID,
		ConsumerElementID: modDep.ID,
		ServiceID:         &svcProv.ID,
		ProviderElementID: models.UintPtr(modProv.ID),
		CreatedBy:         1,
	}).Error
	if _, err := UpsertArchProfile(db, tree.Product.ID, modDep.ID, UpsertArchProfileInput{ModuleKind: &kindLib}); !errors.Is(err, ErrContractLibNoDepend) {
		t.Fatalf("expected ErrContractLibNoDepend, got %v", err)
	}

	// 3. CONTRACT_LIB 已定义 ServiceContract 时禁止降级为 BUSINESS
	if _, err := UpsertArchProfile(db, tree.Product.ID, modLib.ID, UpsertArchProfileInput{ModuleKind: &kindLib}); err != nil {
		t.Fatalf("set modLib CONTRACT_LIB failed: %v", err)
	}
	_ = db.Create(&models.ServiceContract{
		ProductID:        tree.Product.ID,
		ServiceName:      "guard.v1.ContractSvc",
		DefinerElementID: modLib.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
		ImplKeyLabel:     "impl",
	}).Error
	if _, err := UpsertArchProfile(db, tree.Product.ID, modLib.ID, UpsertArchProfileInput{ModuleKind: &kindBiz}); !errors.Is(err, ErrContractLibCannotSwitchToBusiness) {
		t.Fatalf("expected ErrContractLibCannotSwitchToBusiness, got %v", err)
	}
}

func TestArchElementSyncReconciler_DetachedAndSelfHeal(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	admin := models.User{Username: "reconcile_admin", Name: "RecAdmin", Email: "rec_admin@test.local", Password: "x", IsActive: true, Roles: datatypes.JSON(`["contract_admin"]`)}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatalf("create admin failed: %v", err)
	}
	treeA, err := models.SeedTestProductTree(db, "REC_A", &admin.ID)
	if err != nil {
		t.Fatalf("SeedTestProductTree A failed: %v", err)
	}
	treeB, err := models.SeedTestProductTree(db, "REC_B", &admin.ID)
	if err != nil {
		t.Fatalf("SeedTestProductTree B failed: %v", err)
	}

	modDel := models.PlatformArchElement{Identifier: "REC_DEL", NameCn: "待删模块", NameEn: "REC_DEL", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(treeA.Group.ID)}
	modType := models.PlatformArchElement{Identifier: "REC_TYPE", NameCn: "类型变更模块", NameEn: "REC_TYPE", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(treeA.Group.ID)}
	modMove := models.PlatformArchElement{Identifier: "REC_MOVE", NameCn: "跨产品迁移模块", NameEn: "REC_MOVE", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(treeA.Group.ID)}
	for _, m := range []*models.PlatformArchElement{&modDel, &modType, &modMove} {
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("create %s failed: %v", m.Identifier, err)
		}
		if _, err := models.EnsureArchProfile(db, treeA.Product.ID, *m, admin.ID); err != nil {
			t.Fatalf("EnsureArchProfile %s failed: %v", m.Identifier, err)
		}
	}

	// 1. 删除 / 改类型 / 跨产品迁移 -> 均标记 DETACHED 并触发 ARCH_ELEMENT_DETACHED 通知
	if err := db.Delete(&modDel).Error; err != nil {
		t.Fatalf("delete modDel failed: %v", err)
	}
	if err := db.Model(&modType).Update("type", models.ArchElemTypeGroup).Error; err != nil {
		t.Fatalf("update modType failed: %v", err)
	}
	if err := db.Model(&modMove).Update("parent_id", treeB.Group.ID).Error; err != nil {
		t.Fatalf("move modMove failed: %v", err)
	}

	rec := NewArchElementSyncReconciler(db, nil)
	sum1, err := rec.ReconcileProduct(context.Background(), treeA.Product.ID)
	if err != nil {
		t.Fatalf("ReconcileProduct 1 failed: %v", err)
	}
	if sum1.DetachedCount != 3 {
		t.Fatalf("expected DetachedCount=3, got %+v", sum1)
	}

	checkProf := func(elemID uint, wantStatus, wantReason string) {
		t.Helper()
		var p models.ArchProfile
		if err := db.Where("arch_element_id = ?", elemID).First(&p).Error; err != nil {
			t.Fatalf("load profile %d failed: %v", elemID, err)
		}
		if p.Status != wantStatus || p.DetachedReason != wantReason {
			t.Fatalf("elem %d expected (%s, %s), got (%s, %s)", elemID, wantStatus, wantReason, p.Status, p.DetachedReason)
		}
	}
	checkProf(modDel.ID, models.ArchProfileStatusDetached, models.DetachedReasonElementDeleted)
	checkProf(modType.ID, models.ArchProfileStatusDetached, models.DetachedReasonTypeChanged)
	checkProf(modMove.ID, models.ArchProfileStatusDetached, models.DetachedReasonProductMoved)

	var notifCnt int64
	_ = db.Model(&models.Notification{}).Where("product_id = ? AND category = ? AND recipient_user_id = ?", treeA.Product.ID, models.NotifCategoryArchDetached, admin.ID).Count(&notifCnt).Error
	if notifCnt != 3 {
		t.Fatalf("expected 3 ARCH_ELEMENT_DETACHED notifications for admin, got %d", notifCnt)
	}

	// 2. 恢复节点 -> 自愈恢复为 ACTIVE
	restored := models.PlatformArchElement{
		ID:         modDel.ID,
		Identifier: "REC_DEL_RESTORED",
		NameCn:     "已恢复模块",
		NameEn:     "REC_DEL_RESTORED",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(treeA.Group.ID),
	}
	if err := db.Create(&restored).Error; err != nil {
		t.Fatalf("restore modDel failed: %v", err)
	}
	if err := db.Model(&modType).Update("type", models.ArchElemTypeModule).Error; err != nil {
		t.Fatalf("restore modType failed: %v", err)
	}
	if err := db.Model(&modMove).Update("parent_id", treeA.Group.ID).Error; err != nil {
		t.Fatalf("restore modMove failed: %v", err)
	}

	sum2, err := rec.ReconcileProduct(context.Background(), treeA.Product.ID)
	if err != nil {
		t.Fatalf("ReconcileProduct 2 failed: %v", err)
	}
	if sum2.HealedCount != 3 {
		t.Fatalf("expected HealedCount=3, got %+v", sum2)
	}
	checkProf(modDel.ID, models.ArchProfileStatusActive, "")
	checkProf(modType.ID, models.ArchProfileStatusActive, "")
	checkProf(modMove.ID, models.ArchProfileStatusActive, "")
}

func TestIsUserElementStakeholder_AncestorChainAndRelatedDevelopers(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	subOwner := models.User{Username: "st_sub_owner", Name: "SubOwner", Email: "sub@test.local", Password: "x", IsActive: true, Roles: datatypes.JSON(`["developer"]`)}
	relDev := models.User{Username: "st_rel_dev", Name: "RelDev", Email: "dev@test.local", Password: "x", IsActive: true, Roles: datatypes.JSON(`["developer"]`)}
	outsider := models.User{Username: "st_outsider", Name: "Outsider", Email: "out@test.local", Password: "x", IsActive: true, Roles: datatypes.JSON(`["developer"]`)}
	for _, u := range []*models.User{&subOwner, &relDev, &outsider} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %s failed: %v", u.Username, err)
		}
	}

	prod := models.PlatformArchElement{Identifier: "RBAC_P", NameCn: "RBAC产品", NameEn: "RBAC_P", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "RBAC_S", NameCn: "RBAC子系统", NameEn: "RBAC_S", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID), OwnerID: &subOwner.ID}
	_ = db.Create(&sub).Error
	grp := models.PlatformArchElement{Identifier: "RBAC_G", NameCn: "RBAC组", NameEn: "RBAC_G", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&grp).Error
	devsJSON, _ := json.Marshal([]uint{relDev.ID})
	mod := models.PlatformArchElement{
		Identifier:        "RBAC_M",
		NameCn:            "RBAC模块",
		NameEn:            "RBAC_M",
		Type:              models.ArchElemTypeModule,
		ParentID:          models.UintPtr(grp.ID),
		OwnerID:           nil,
		RelatedDevelopers: datatypes.JSON(devsJSON),
	}
	_ = db.Create(&mod).Error

	if !IsUserElementStakeholder(db, mod.ID, subOwner.ID, false) {
		t.Errorf("expected subOwner to inherit stakeholder access via ancestor chain")
	}
	if IsUserElementStakeholder(db, mod.ID, relDev.ID, false) {
		t.Errorf("expected related_developer to be excluded when includeDevelopers=false")
	}
	if !IsUserElementStakeholder(db, mod.ID, relDev.ID, true) {
		t.Errorf("expected related_developer to be included when includeDevelopers=true")
	}
	if IsUserElementStakeholder(db, mod.ID, outsider.ID, true) {
		t.Errorf("expected outsider to have no stakeholder access")
	}
}
