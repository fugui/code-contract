package remediation

import (
	"context"
	"fmt"
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
)

func TestNotifier_AncestorOwnerRecipientsAndDeepLinks(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}

	prodOwner := models.User{Username: "n_prod_owner", Email: "n_prod@example.com", Name: "产品负责人", IsActive: true}
	subOwner := models.User{Username: "n_sub_owner", Email: "n_sub@example.com", Name: "子系统负责人", IsActive: true}
	outsider := models.User{Username: "n_outsider", Email: "n_out@example.com", Name: "无关成员", IsActive: true}
	db.Create(&prodOwner)
	db.Create(&subOwner)
	db.Create(&outsider)

	prodOID := prodOwner.ID
	subOID := subOwner.ID
	tree, err := models.SeedTestProductTree(db, "NOTIF_PROD", &prodOID)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	db.Model(&models.PlatformArchElement{}).Where("id = ?", tree.Subsystem.ID).Update("owner_id", subOID)

	plan := models.RemediationPlan{
		ID:                 42,
		ProductID:          tree.Product.ID,
		ProductCode:        tree.Product.Identifier,
		SubsystemElementID: &tree.Subsystem.ID,
		SubsystemCode:      tree.Subsystem.Identifier,
		PlanID:             "remp_notif_001",
		GitRepoID:          101,
		PlatformRepoID:     9001,
		RepoName:           "billing-service",
		PlanVersion:        1,
		Wave:               models.RemediationWave1,
		Status:             models.RemediationStatusDraft,
		TotalItems:         3,
		L1Count:            2,
		ManualOnlyCount:    1,
		VerifiedCount:      2,
		GeneratedAt:        time.Now().UTC(),
		ExpiresAt:          time.Now().UTC().Add(14 * 24 * time.Hour),
	}

	ctx := context.Background()
	if err := NotifyPlanGenerated(ctx, db, nil, plan); err != nil {
		t.Fatalf("NotifyPlanGenerated 失败: %v", err)
	}
	if err := NotifyPlanVerified(ctx, db, nil, plan); err != nil {
		t.Fatalf("NotifyPlanVerified 失败: %v", err)
	}

	var notifs []models.Notification
	if err := db.Where("source_type = ?", models.NotifSourceRemediationPlan).
		Order("id ASC").Find(&notifs).Error; err != nil {
		t.Fatalf("查询通知失败: %v", err)
	}
	// prodOwner + subOwner × 2 类别 = 4 条通知，outsider 为 0
	if len(notifs) != 4 {
		t.Fatalf("预期生成 4 条精准通知，实得 %d", len(notifs))
	}
	expectedLink := fmt.Sprintf("/proto-remediation?plan_id=remp_notif_001&product_id=%d", tree.Product.ID)
	for _, n := range notifs {
		if n.ProductID != tree.Product.ID || n.LinkURL != expectedLink {
			t.Fatalf("通知 ProductID 或深链异常: %+v", n)
		}
		if n.RecipientUserID == outsider.ID {
			t.Fatalf("不应推送给无关人员: %+v", n)
		}
	}
}
