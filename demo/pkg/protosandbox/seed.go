package protosandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"code-common/backend/depttree"
	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SeedOptions 控制沙箱数据库播种行为。
type SeedOptions struct {
	IncludeScaleRepos bool
	SeedBindings      bool
}

// SeedSummary 汇总沙箱播种结果。
type SeedSummary struct {
	RepositoriesUpserted int      `json:"repositories_upserted"`
	SubsystemsUpserted   int      `json:"subsystems_upserted"`
	ModulesUpserted      int      `json:"modules_upserted"`
	ServicesUpserted     int      `json:"services_upserted"`
	VocabTermsUpserted   int      `json:"vocab_terms_upserted"`
	Warnings             []string `json:"warnings,omitempty"`
}

// CleanSummary 汇总沙箱彻底清理结果。
type CleanSummary struct {
	RepositoriesDeleted int64 `json:"repositories_deleted"`
	GitReposDeleted     int64 `json:"git_repos_deleted"`
	SchemasDeleted      int64 `json:"schemas_deleted"`
	ArchModulesDeleted  int64 `json:"arch_modules_deleted"`
	VocabDeleted        int64 `json:"vocab_deleted"`
	CacheRemoved        bool  `json:"cache_removed"`
}

// SeedSandboxDB 幂等播种 SANDBOX_DEMO 产品四级树、平台 repositories（附 subsystem_id）、对齐仓与可选物理绑定。
func SeedSandboxDB(ctx context.Context, db *gorm.DB, fixtures []RepoFixture, opts SeedOptions) (*SeedSummary, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	summary := &SeedSummary{}

	org, err := ensureSandboxOrgAndUsers(ctx, db)
	if err != nil {
		return nil, err
	}
	user := org.ownerOrDefault("zhangmingyuan")

	// 0. 先播种 SANDBOX_DEMO 产品与 SBX_* 子系统（按 parent_id 隔离，不与 CODE_SANDBOX 的同名子系统冲突）
	productEl, subByCode, fgBySubCode, err := ensureSandboxTreeBase(ctx, db, org, summary)
	if err != nil {
		return nil, err
	}

	subCodeForServiceGroup := map[string]string{
		"SBX-PLATFORM": "SBX_PLATFORM",
		"SBX-TRADE":    "SBX_TRADE",
		"SBX-ASSET":    "SBX_ASSET",
		"SBX-FULFILL":  "SBX_FULFILL",
		"SBX-PAYMENT":  "SBX_PAYMENT",
		"SBX-FAB":      "SBX_FABCTRL",
		"SBX-TOOLS":    "SBX_PLATFORM",
	}

	// 1. 播种平台 repositories 表（仅 sandbox-* 命名空间，按领域精确分配部门、负责人与相关成员）
	repoIDByName := make(map[string]uint, len(fixtures))
	for _, fx := range fixtures {
		sg := strings.TrimSpace(fx.ServiceGroup)
		if len(sg) > 30 {
			sg = sg[:30]
		}
		var subIDPtr *uint
		if subCode, ok := subCodeForServiceGroup[sg]; ok {
			if subEl, exists := subByCode[subCode]; exists {
				sid := subEl.ID
				subIDPtr = &sid
			}
		}

		assign := resolveRepoOrgAssignment(fx.Name, sg, org)
		memberRaw, mErr := json.Marshal(assign.memberIDs)
		if mErr != nil {
			return nil, fmt.Errorf("序列化仓库 %s related_members 失败: %w", fx.Name, mErr)
		}

		var existing models.Repository
		findErr := db.WithContext(ctx).Where("name = ?", fx.Name).First(&existing).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			rec := models.Repository{
				DepartmentID:   &assign.deptID,
				SubsystemID:    subIDPtr,
				Name:           fx.Name,
				URL:            fx.RepoURL(),
				HTTPURL:        fx.RepoURL(),
				OwnerID:        assign.ownerID,
				Branch:         fx.Branch,
				ServiceGroup:   sg,
				RelatedMembers: datatypes.JSON(memberRaw),
				IsActive:       true,
			}
			if cErr := db.WithContext(ctx).Create(&rec).Error; cErr != nil {
				return nil, fmt.Errorf("创建平台仓 %s 失败: %w", fx.Name, cErr)
			}
			repoIDByName[fx.Name] = rec.ID
			summary.RepositoriesUpserted++
		} else if findErr != nil {
			return nil, fmt.Errorf("查询平台仓 %s 失败: %w", fx.Name, findErr)
		} else {
			if existing.URL != fx.RepoURL() {
				return nil, fmt.Errorf("平台已有同名非沙箱仓库 %s", fx.Name)
			}
			if uErr := db.WithContext(ctx).Model(&existing).Updates(map[string]any{
				"department_id":   assign.deptID,
				"subsystem_id":    subIDPtr,
				"url":             fx.RepoURL(),
				"http_url":        fx.RepoURL(),
				"owner_id":        assign.ownerID,
				"branch":          fx.Branch,
				"service_group":   sg,
				"related_members": datatypes.JSON(memberRaw),
				"is_active":       true,
			}).Error; uErr != nil {
				return nil, fmt.Errorf("更新平台仓 %s 失败: %w", fx.Name, uErr)
			}
			repoIDByName[fx.Name] = existing.ID
			summary.RepositoriesUpserted++
		}
	}

	// 2. 播种逻辑模块（含直挂子系统样本、公共 N:M 模块、owner/fd_code/related_developers 与 artifacts/repo_id 元数据）、服务、依赖及可选物理绑定
	if err := seedSandboxArchitecture(ctx, db, org, productEl, subByCode, fgBySubCode, repoIDByName, opts.SeedBindings, summary); err != nil {
		return nil, err
	}

	// 3. 对齐 contract_git_repos 并自动归入 SANDBOX_DEMO 产品域
	if _, _, _, alignErr := gitclient.AlignProductRepositories(ctx, db, productEl.ID); alignErr != nil {
		return nil, fmt.Errorf("对齐 contract_git_repos 失败: %w", alignErr)
	}

	// 4. 播种标准词库（SANDBOX_DEMO 领域）
	if err := seedSandboxVocab(ctx, db, user.ID, summary); err != nil {
		return nil, err
	}

	// 5. 增量合并 ADR-27/28 治理配置（保留用户原有全局规则，仅追加沙箱项）
	if err := mergeSandboxGovernanceConfig(ctx, db, productEl.ID); err != nil {
		return nil, err
	}

	return summary, nil
}

type sandboxOrg struct {
	deptsByCode map[string]models.Department
	usersByName map[string]models.User
	fallbackID  uint
	fallbackDep uint
}

func (o *sandboxOrg) ownerOrDefault(username string) models.User {
	if u, ok := o.usersByName[username]; ok && u.ID > 0 {
		return u
	}
	for _, u := range o.usersByName {
		if u.ID > 0 {
			return u
		}
	}
	return models.User{ID: o.fallbackID}
}

func (o *sandboxOrg) deptOrDefault(code string) models.Department {
	if d, ok := o.deptsByCode[code]; ok && d.ID > 0 {
		return d
	}
	if d, ok := o.deptsByCode["SBX_ORG"]; ok && d.ID > 0 {
		return d
	}
	return models.Department{ID: o.fallbackDep}
}

type repoOrgAssignment struct {
	deptID    uint
	ownerID   uint
	memberIDs []uint
}

func resolveRepoOrgAssignment(repoName, serviceGroup string, org *sandboxOrg) repoOrgAssignment {
	type rule struct {
		deptCode string
		owner    string
		members  []string
	}
	byRepo := map[string]rule{
		"sandbox-common-base":     {"SBX_ORG", "zhangmingyuan", []string{"zhangmingyuan", "linzhiyuan", "zhoujiahe"}},
		"sandbox-order-gateway":   {"SBX_TEAM_GW", "suqinglan", []string{"suqinglan", "zhaozimo", "zhoujiahe"}},
		"sandbox-account-svc":     {"SBX_TEAM_ACCOUNT", "guchangan", []string{"guchangan", "hemingze", "zhoujiahe"}},
		"sandbox-inventory-svc":   {"SBX_TEAM_INVENTORY", "xieyunshu", []string{"xieyunshu", "linqingya", "zhoujiahe"}},
		"sandbox-payment-alipay":  {"SBX_TEAM_PAYMENT", "songqinghuan", []string{"songqinghuan", "gaoyuchen", "zhoujiahe"}},
		"sandbox-payment-wechat":  {"SBX_TEAM_PAYMENT", "gaoyuchen", []string{"gaoyuchen", "songqinghuan", "zhoujiahe"}},
		"sandbox-fab-motion":      {"SBX_TEAM_MOTION", "chenxinghe", []string{"chenxinghe", "wangsiyuan", "linzhiyuan"}},
		"sandbox-fab-optics":      {"SBX_DEPT_EQUIP", "linzhiyuan", []string{"linzhiyuan", "chenxinghe"}},
		"sandbox-fab-sensor-copy": {"SBX_TEAM_MOTION", "wangsiyuan", []string{"wangsiyuan", "chenxinghe"}},
		"sandbox-fab-broken":      {"SBX_DEPT_EQUIP", "wangsiyuan", []string{"wangsiyuan", "linzhiyuan"}},
		"sandbox-3m-legacy":       {"SBX_DEPT_EQUIP", "linzhiyuan", []string{"linzhiyuan"}},
		"sandbox-no-proto-app":    {"SBX_TEAM_RISK", "shenmobai", []string{"shenmobai", "wumingzhe"}},
		"sandbox-unassigned-svc":  {"SBX_ORG", "sandbox-bot", []string{"sandbox-bot"}},
		"sandbox-missing-cache":   {"SBX_TEAM_GW", "zhaozimo", []string{"zhaozimo", "suqinglan"}},
	}
	r, ok := byRepo[repoName]
	if !ok {
		switch serviceGroup {
		case "SBX-TRADE":
			r = rule{"SBX_TEAM_GW", "suqinglan", []string{"suqinglan", "zhaozimo"}}
		case "SBX-ASSET":
			r = rule{"SBX_TEAM_ACCOUNT", "guchangan", []string{"guchangan", "hemingze"}}
		case "SBX-FULFILL":
			r = rule{"SBX_TEAM_INVENTORY", "xieyunshu", []string{"xieyunshu", "linqingya"}}
		case "SBX-PAYMENT":
			r = rule{"SBX_TEAM_PAYMENT", "songqinghuan", []string{"songqinghuan", "gaoyuchen"}}
		case "SBX-FAB":
			r = rule{"SBX_TEAM_MOTION", "chenxinghe", []string{"chenxinghe", "wangsiyuan"}}
		case "SBX-TOOLS":
			r = rule{"SBX_TEAM_RISK", "shenmobai", []string{"shenmobai", "wumingzhe"}}
		default:
			r = rule{"SBX_ORG", "zhangmingyuan", []string{"zhangmingyuan"}}
		}
	}
	dept := org.deptOrDefault(r.deptCode)
	owner := org.ownerOrDefault(r.owner)
	seen := make(map[uint]bool, len(r.members))
	members := make([]uint, 0, len(r.members))
	for _, uname := range r.members {
		u := org.ownerOrDefault(uname)
		if u.ID > 0 && !seen[u.ID] {
			seen[u.ID] = true
			members = append(members, u.ID)
		}
	}
	return repoOrgAssignment{deptID: dept.ID, ownerID: owner.ID, memberIDs: members}
}

// ensureSandboxOrgAndUsers 复用 code-sandbox 已建好的 SBX_* 三级部门树与 @sandbox.local 人员；
// 若在空白隔离库中不存在，则按 depttree 规范幂等创建。
func ensureSandboxOrgAndUsers(ctx context.Context, db *gorm.DB) (*sandboxOrg, error) {
	org := &sandboxOrg{
		deptsByCode: make(map[string]models.Department),
		usersByName: make(map[string]models.User),
	}

	deptDefs := []struct {
		code       string
		name       string
		parentCode string
		level      int
		leaderEmp  string
	}{
		{"SBX_ORG", "仿真研发中心", "", 0, "SBX1001"},
		{"SBX_DEPT_EQUIP", "精密装备软件部", "SBX_ORG", 1, "SBX1002"},
		{"SBX_TEAM_MOTION", "运动控制研发组", "SBX_DEPT_EQUIP", 2, "SBX1003"},
		{"SBX_DEPT_TRADE", "核心交易平台部", "SBX_ORG", 1, "SBX1004"},
		{"SBX_TEAM_GW", "交易网关研发组", "SBX_DEPT_TRADE", 2, "SBX1005"},
		{"SBX_TEAM_ACCOUNT", "账户资产研发组", "SBX_DEPT_TRADE", 2, "SBX1013"},
		{"SBX_TEAM_INVENTORY", "库存履约研发组", "SBX_DEPT_TRADE", 2, "SBX1014"},
		{"SBX_TEAM_PAYMENT", "支付渠道研发组", "SBX_DEPT_TRADE", 2, "SBX1015"},
		{"SBX_DEPT_RISK", "智能风控研发部", "SBX_ORG", 1, "SBX1007"},
		{"SBX_TEAM_RISK", "风控引擎研发组", "SBX_DEPT_RISK", 2, "SBX1008"},
	}

	for _, sp := range deptDefs {
		var dept models.Department
		err := db.WithContext(ctx).Where("dept_code = ?", sp.code).First(&dept).Error
		var parentID *uint
		parentIDPath := ""
		parentDeptPath := ""
		if sp.parentCode != "" {
			if p, ok := org.deptsByCode[sp.parentCode]; ok {
				pid := p.ID
				parentID = &pid
				parentIDPath = p.IDPath
				parentDeptPath = p.DeptPath
			}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			dept = models.Department{
				Name:      sp.name,
				DeptCode:  sp.code,
				ParentID:  parentID,
				Level:     sp.level,
				ExtSource: "sandbox",
			}
			if cErr := db.WithContext(ctx).Create(&dept).Error; cErr != nil {
				return nil, fmt.Errorf("创建沙箱部门 %s 失败: %w", sp.code, cErr)
			}
			idPath := depttree.BuildIDPath(parentIDPath, dept.ID)
			deptPath := depttree.BuildDeptPath(parentDeptPath, sp.name)
			if uErr := db.WithContext(ctx).Model(&dept).Updates(map[string]any{
				"id_path":   idPath,
				"dept_path": deptPath,
			}).Error; uErr != nil {
				return nil, fmt.Errorf("更新沙箱部门 %s 路径失败: %w", sp.code, uErr)
			}
			dept.IDPath = idPath
			dept.DeptPath = deptPath
		} else if err != nil {
			return nil, fmt.Errorf("查询沙箱部门 %s 失败: %w", sp.code, err)
		}
		org.deptsByCode[sp.code] = dept
		if org.fallbackDep == 0 {
			org.fallbackDep = dept.ID
		}
	}

	userDefs := []struct {
		username string
		name     string
		empID    string
		uniqueID string
		deptCode string
	}{
		{"sandbox-bot", "沙箱机器人", "SBX1000", "sbx-u-1000", "SBX_ORG"},
		{"zhangmingyuan", "张明远", "SBX1001", "sbx-u-1001", "SBX_ORG"},
		{"linzhiyuan", "林致远", "SBX1002", "sbx-u-1002", "SBX_DEPT_EQUIP"},
		{"chenxinghe", "陈星河", "SBX1003", "sbx-u-1003", "SBX_TEAM_MOTION"},
		{"zhoujiahe", "周嘉禾", "SBX1004", "sbx-u-1004", "SBX_DEPT_TRADE"},
		{"suqinglan", "苏清澜", "SBX1005", "sbx-u-1005", "SBX_TEAM_GW"},
		{"xuzhiwei", "许知微", "SBX1007", "sbx-u-1007", "SBX_DEPT_RISK"},
		{"shenmobai", "沈墨白", "SBX1008", "sbx-u-1008", "SBX_TEAM_RISK"},
		{"wangsiyuan", "王思源", "SBX1009", "sbx-u-1009", "SBX_TEAM_MOTION"},
		{"zhaozimo", "赵子墨", "SBX1010", "sbx-u-1010", "SBX_TEAM_GW"},
		{"wumingzhe", "吴明哲", "SBX1012", "sbx-u-1012", "SBX_TEAM_RISK"},
		{"guchangan", "顾长安", "SBX1013", "sbx-u-1013", "SBX_TEAM_ACCOUNT"},
		{"xieyunshu", "谢云舒", "SBX1014", "sbx-u-1014", "SBX_TEAM_INVENTORY"},
		{"songqinghuan", "宋清欢", "SBX1015", "sbx-u-1015", "SBX_TEAM_PAYMENT"},
		{"hemingze", "何明泽", "SBX1016", "sbx-u-1016", "SBX_TEAM_ACCOUNT"},
		{"linqingya", "林清雅", "SBX1017", "sbx-u-1017", "SBX_TEAM_INVENTORY"},
		{"gaoyuchen", "高宇晨", "SBX1018", "sbx-u-1018", "SBX_TEAM_PAYMENT"},
	}

	usersByEmp := make(map[string]models.User, len(userDefs))
	for _, sp := range userDefs {
		email := sp.username + "@sandbox.local"
		var u models.User
		err := db.WithContext(ctx).Where("email = ?", email).First(&u).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			dept := org.deptOrDefault(sp.deptCode)
			deptID := dept.ID
			uidCopy := sp.uniqueID
			u = models.User{
				UniqueID:     &uidCopy,
				EmployeeID:   sp.empID,
				EmployeeType: "FTE",
				Email:        email,
				Username:     sp.username,
				Name:         sp.name,
				Password:     "!disabled-sandbox-account!",
				RegMethod:    "sandbox",
				IsActive:     true,
				Roles:        datatypes.JSON(`["user"]`),
				DepartmentID: &deptID,
				IDPath:       dept.IDPath,
				DeptPath:     dept.DeptPath,
			}
			if cErr := db.WithContext(ctx).Create(&u).Error; cErr != nil {
				return nil, fmt.Errorf("创建沙箱用户 %s 失败: %w", sp.username, cErr)
			}
		} else if err != nil {
			return nil, fmt.Errorf("查询沙箱用户 %s 失败: %w", sp.username, err)
		}
		org.usersByName[sp.username] = u
		usersByEmp[sp.empID] = u
		if org.fallbackID == 0 {
			org.fallbackID = u.ID
		}
	}

	// 若部门缺少负责人，补齐 LeaderID / ManagerEmpNo
	for _, sp := range deptDefs {
		dept, ok := org.deptsByCode[sp.code]
		if !ok || (dept.LeaderID != nil && *dept.LeaderID > 0) {
			continue
		}
		leader, ok := usersByEmp[sp.leaderEmp]
		if !ok {
			continue
		}
		if uErr := db.WithContext(ctx).Model(&models.Department{}).Where("id = ?", dept.ID).Updates(map[string]any{
			"leader_id":      leader.ID,
			"manager_emp_no": leader.EmployeeID,
		}).Error; uErr != nil {
			return nil, fmt.Errorf("更新沙箱部门 %s 负责人失败: %w", sp.code, uErr)
		}
	}

	return org, nil
}

// ensureSandboxArchElement 按 (type, identifier, parent_id) 精确查找或创建节点，
// 避免 SANDBOX_DEMO 与 CODE_SANDBOX 下的同名子系统（如 SBX_TRADE）互相覆盖。
func ensureSandboxArchElement(ctx context.Context, db *gorm.DB, elemType, identifier, nameCn string, parentID *uint, ownerID uint, desc string) (models.PlatformArchElement, error) {
	var el models.PlatformArchElement
	q := db.WithContext(ctx).Where("type = ? AND identifier = ?", elemType, identifier)
	if parentID == nil {
		q = q.Where("parent_id IS NULL")
	} else {
		q = q.Where("parent_id = ?", *parentID)
	}
	err := q.First(&el).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		el = models.PlatformArchElement{
			Type:        elemType,
			Identifier:  identifier,
			NameCn:      nameCn,
			NameEn:      identifier,
			ParentID:    parentID,
			OwnerID:     &ownerID,
			Description: desc,
		}
		if cErr := db.WithContext(ctx).Create(&el).Error; cErr != nil {
			return el, fmt.Errorf("创建平台架构节点 %s/%s 失败: %w", elemType, identifier, cErr)
		}
		return el, nil
	}
	if err != nil {
		return el, err
	}
	if uErr := db.WithContext(ctx).Model(&el).Updates(map[string]any{
		"name_cn":     nameCn,
		"owner_id":    ownerID,
		"description": desc,
	}).Error; uErr != nil {
		return el, fmt.Errorf("更新平台架构节点 %s/%s 失败: %w", elemType, identifier, uErr)
	}
	el.OwnerID = &ownerID
	return el, nil
}

func ensureSandboxTreeBase(ctx context.Context, db *gorm.DB, org *sandboxOrg, summary *SeedSummary) (models.PlatformArchElement, map[string]models.PlatformArchElement, map[string]models.PlatformArchElement, error) {
	prodOwner := org.ownerOrDefault("zhangmingyuan")
	productEl, err := ensureSandboxArchElement(ctx, db, models.ArchElemTypeProduct, "SANDBOX_DEMO", "沙箱演示产品", nil, prodOwner.ID, "code-contract 本地沙箱数字孪生产品域")
	if err != nil {
		return models.PlatformArchElement{}, nil, nil, err
	}
	productID := productEl.ID

	subSpecs := []struct {
		Code  string
		Name  string
		Layer int
		Owner string
		Desc  string
	}{
		{"SBX_PLATFORM", "沙箱公共基础域", 1, "zhangmingyuan", "公共类型与多实现契约定义库"},
		{"SBX_ASSET", "沙箱账户资产域", 2, "guchangan", "用户钱包与账户余额服务"},
		{"SBX_FULFILL", "沙箱库存履约域", 2, "xieyunshu", "商品 SKU 库存锁定与履约"},
		{"SBX_PAYMENT", "沙箱支付渠道域", 2, "songqinghuan", "多实现支付网关集群"},
		{"SBX_TRADE", "沙箱交易网关域", 3, "suqinglan", "电商订单聚合与 Saga 编排"},
		{"SBX_FABCTRL", "沙箱设备控制域", 2, "linzhiyuan", "脱敏 uService 晶圆运动与光学控制"},
	}

	subByCode := make(map[string]models.PlatformArchElement, len(subSpecs))
	fgBySubCode := make(map[string]models.PlatformArchElement, len(subSpecs))
	for _, sp := range subSpecs {
		owner := org.ownerOrDefault(sp.Owner)
		sub, sErr := ensureSandboxArchElement(ctx, db, models.ArchElemTypeSubsystem, sp.Code, sp.Name, &productEl.ID, owner.ID, sp.Desc)
		if sErr != nil {
			return productEl, nil, nil, sErr
		}
		prof, pErr := models.EnsureArchProfile(db.WithContext(ctx), productID, sub, owner.ID)
		if pErr != nil {
			return productEl, nil, nil, pErr
		}
		if prof.LayerLevel != sp.Layer {
			if uErr := db.WithContext(ctx).Model(&prof).Update("layer_level", sp.Layer).Error; uErr != nil {
				return productEl, nil, nil, uErr
			}
		}
		subByCode[sp.Code] = sub
		summary.SubsystemsUpserted++

		fgCode := sp.Code + "_ROOT"
		fg, fErr := ensureSandboxArchElement(ctx, db, models.ArchElemTypeGroup, fgCode, sp.Name+"核心组", &sub.ID, owner.ID, sp.Desc)
		if fErr != nil {
			return productEl, nil, nil, fErr
		}
		fgBySubCode[sp.Code] = fg
	}
	return productEl, subByCode, fgBySubCode, nil
}

func seedSandboxArchitecture(
	ctx context.Context,
	db *gorm.DB,
	org *sandboxOrg,
	productEl models.PlatformArchElement,
	subByCode map[string]models.PlatformArchElement,
	fgBySubCode map[string]models.PlatformArchElement,
	repoIDByName map[string]uint,
	seedBindings bool,
	summary *SeedSummary,
) error {
	productID := productEl.ID
	uid := org.ownerOrDefault("zhangmingyuan").ID

	procByCode := make(map[string]models.ArchProcess)
	if seedBindings {
		pgrpSpecs := []struct {
			Code string
			Name string
		}{
			{"SBX_ECOM_CLUSTER", "沙箱电商微前端集群"},
			{"SBX_FAB_CLUSTER", "沙箱设备控制集群"},
		}
		pgrpByCode := make(map[string]models.ArchProcessGroup, len(pgrpSpecs))
		for i, sp := range pgrpSpecs {
			var pg models.ArchProcessGroup
			err := db.WithContext(ctx).Where("product_id = ? AND code = ?", productID, sp.Code).First(&pg).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				pg = models.ArchProcessGroup{
					ProductID: productID,
					Code:      sp.Code,
					Name:      sp.Name,
					SortOrder: i + 1,
					CreatedBy: uid,
					UpdatedBy: uid,
				}
				if cErr := db.WithContext(ctx).Create(&pg).Error; cErr != nil {
					return fmt.Errorf("创建进程组 %s 失败: %w", sp.Code, cErr)
				}
			} else if err != nil {
				return err
			}
			pgrpByCode[sp.Code] = pg
		}

		procSpecs := []struct {
			Code      string
			Name      string
			GroupCode string
			Port      int
			Role      string
			Cmd       string
		}{
			{"sbx-sut-order", "订单中枢网关 (SUT)", "SBX_ECOM_CLUSTER", 9001, models.ArchProcRoleDual, "sut-order"},
			{"sbx-backend-account", "账户资产服务", "SBX_ECOM_CLUSTER", 9002, models.ArchProcRoleServer, "backend-account"},
			{"sbx-backend-inventory", "库存履约服务", "SBX_ECOM_CLUSTER", 9003, models.ArchProcRoleServer, "backend-inventory"},
			{"sbx-payment-alipay", "支付宝支付通道", "SBX_ECOM_CLUSTER", 9004, models.ArchProcRoleServer, "backend-payment --channel=ALIPAY"},
			{"sbx-payment-wechat", "微信支付通道", "SBX_ECOM_CLUSTER", 9005, models.ArchProcRoleServer, "backend-payment --channel=WECHAT"},
			{"sbx-client-tui", "电商终端客户端", "SBX_ECOM_CLUSTER", 0, models.ArchProcRoleClientOnly, "client"},
			{"sbx-motion-ctrl", "晶圆台运动控制进程", "SBX_FAB_CLUSTER", 9101, models.ArchProcRoleServer, "fab-motion-ctrl"},
		}
		for i, sp := range procSpecs {
			var ap models.ArchProcess
			err := db.WithContext(ctx).Where("product_id = ? AND code = ?", productID, sp.Code).First(&ap).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				grpID := pgrpByCode[sp.GroupCode].ID
				ap = models.ArchProcess{
					ProductID:         productID,
					GroupID:           &grpID,
					Code:              sp.Code,
					Name:              sp.Name,
					DefaultListenPort: sp.Port,
					DefaultCmdPattern: sp.Cmd,
					DeclaredRole:      sp.Role,
					Lifecycle:         models.ArchProcLifecycleConfirmed,
					Origin:            models.ArchProcOriginManual,
					SortOrder:         i + 1,
					CreatedBy:         uid,
					UpdatedBy:         uid,
				}
				if cErr := db.WithContext(ctx).Create(&ap).Error; cErr != nil {
					return fmt.Errorf("创建进程蓝图 %s 失败: %w", sp.Code, cErr)
				}
			} else if err != nil {
				return err
			}
			procByCode[sp.Code] = ap
		}
	}

	modSpecs := []struct {
		Code         string
		Name         string
		SubCode      string
		DirectToSub  bool
		Kind         string
		ProcCodes    []string
		RepoName     string
		Subdirectory string
		Artifacts    string
		FDCode       string
		Owner        string
		Devs         []string
		Desc         string
	}{
		{"SBX_COMMON_LIB", "电商公共基础类型库", "SBX_PLATFORM", false, models.ModuleKindContractLib, nil, "sandbox-common-base", "demo/proto", "", "FD0401", "zhangmingyuan", []string{"zhangmingyuan", "linzhiyuan"}, "提供 OrderStatusEnum 与 TraceAuditMeta"},
		{"SBX_PAYMENT_LIB", "统一支付多实现契约库", "SBX_PLATFORM", false, models.ModuleKindContractLib, nil, "sandbox-common-base", "demo/proto", "", "FD0402", "zhangmingyuan", []string{"zhangmingyuan", "songqinghuan"}, "定义 demo.payment.PaymentService 接口契约"},
		{"SBX_COMMON_AUTH", "公共鉴权动态库组件", "SBX_PLATFORM", false, models.ModuleKindBusiness, []string{"sbx-sut-order", "sbx-backend-account", "sbx-backend-inventory"}, "", "", "libcommon_auth.so:SCH;common-auth", "FD0403", "zhangmingyuan", []string{"zhangmingyuan"}, "跨子系统复用的 N:M 公共认证组件"},
		{"SBX_ORDER_CORE", "订单聚合编排模块", "SBX_TRADE", false, models.ModuleKindBusiness, []string{"sbx-sut-order"}, "sandbox-order-gateway", "demo/proto", "sut-order:SCH", "FD0404", "suqinglan", []string{"suqinglan", "zhaozimo"}, "对外提供 OrderService-OrderService (demo.order.OrderService)"},
		{"SBX_GATEWAY_DIRECT", "直挂网关入口模块", "SBX_TRADE", true, models.ModuleKindBusiness, nil, "sandbox-order-gateway", "", "gateway-edge:SCH", "FD0405", "suqinglan", []string{"suqinglan"}, "直接挂载在子系统下的 3 级直属模块样本"},
		{"SBX_ACCOUNT_CORE", "账户资产核心模块", "SBX_ASSET", false, models.ModuleKindBusiness, []string{"sbx-backend-account"}, "sandbox-account-svc", "demo/proto", "backend-account:SCH", "FD0406", "guchangan", []string{"guchangan", "hemingze"}, "对外提供 AccountService-AccountService (demo.account.AccountService)"},
		{"SBX_INVENTORY_CORE", "库存履约核心模块", "SBX_FULFILL", false, models.ModuleKindBusiness, []string{"sbx-backend-inventory"}, "sandbox-inventory-svc", "demo/proto", "backend-inventory:SCH", "FD0407", "xieyunshu", []string{"xieyunshu", "linqingya"}, "对外提供 InventoryService-InventoryService (demo.inventory.InventoryService)"},
		{"SBX_PAYMENT_ALIPAY", "支付宝实现模块", "SBX_PAYMENT", false, models.ModuleKindBusiness, []string{"sbx-payment-alipay"}, "sandbox-payment-alipay", "demo/payment/alipay", "alipay-channel:SCH;backend-payment", "FD0408", "songqinghuan", []string{"songqinghuan", "gaoyuchen"}, "PaymentService-Alipay (Alipay) 实现"},
		{"SBX_PAYMENT_WECHAT", "微信实现模块", "SBX_PAYMENT", false, models.ModuleKindBusiness, []string{"sbx-payment-wechat"}, "sandbox-payment-wechat", "demo/payment/wechat", "wechat-channel:SCH;backend-payment", "FD0409", "gaoyuchen", []string{"gaoyuchen", "songqinghuan"}, "PaymentService-WeChat (WeChat) 实现"},
		{"SBX_MOTION_CORE", "晶圆运动控制模块", "SBX_FABCTRL", false, models.ModuleKindBusiness, []string{"sbx-motion-ctrl"}, "sandbox-fab-motion", "motion", "fab-motion-ctrl:SCH", "FD0410", "chenxinghe", []string{"chenxinghe", "wangsiyuan"}, "预留模块，用于体验认领 StageMotionService"},
		{"SBX_OPTICS_CORE", "光学对准控制模块", "SBX_FABCTRL", false, models.ModuleKindBusiness, nil, "sandbox-fab-optics", "pg", "fab-optics-ctrl:SCH", "FD0411", "linzhiyuan", []string{"linzhiyuan", "chenxinghe"}, "光学对准与边界保护样本模块"},
		{"SBX_SENSOR_COPY", "传感器副本比对模块", "SBX_FABCTRL", false, models.ModuleKindBusiness, nil, "sandbox-fab-sensor-copy", "pg", "fab-sensor-copy:SCH", "FD0412", "wangsiyuan", []string{"wangsiyuan", "chenxinghe"}, "等价与不等价契约冲突副本样本"},
		{"SBX_FAB_BROKEN", "异常语法隔离样本模块", "SBX_FABCTRL", false, models.ModuleKindBusiness, nil, "sandbox-fab-broken", "pg", "fab-broken-svc:SCH", "FD0413", "wangsiyuan", []string{"wangsiyuan"}, "Stage B 语法门禁隔离样本"},
		{"SBX_NO_PROTO_APP", "无契约应用模块", "SBX_PLATFORM", false, models.ModuleKindBusiness, nil, "sandbox-no-proto-app", "PG", "no-proto-app:SCH", "FD0414", "shenmobai", []string{"shenmobai", "wumingzhe"}, "大写 PG 目录忽略与晋升测试样本"},
		{"SBX_MISSING_CACHE", "缺失缓存样本模块", "SBX_TRADE", false, models.ModuleKindBusiness, nil, "sandbox-missing-cache", "pg", "missing-cache-svc:SCH", "FD0415", "zhaozimo", []string{"zhaozimo", "suqinglan"}, "本地缓存缺失快速报错样本"},
	}
	modByCode := make(map[string]models.PlatformArchElement, len(modSpecs))
	for _, sp := range modSpecs {
		parent := fgBySubCode[sp.SubCode]
		if sp.DirectToSub {
			parent = subByCode[sp.SubCode]
		}
		modOwner := org.ownerOrDefault(sp.Owner)
		m, mErr := ensureSandboxArchElement(ctx, db, models.ArchElemTypeModule, sp.Code, sp.Name, &parent.ID, modOwner.ID, sp.Desc)
		if mErr != nil {
			return mErr
		}
		var repoPtr *uint
		if sp.RepoName != "" {
			if rid, ok := repoIDByName[sp.RepoName]; ok && rid > 0 {
				rCopy := rid
				repoPtr = &rCopy
			}
		}
		devKeys := make([]string, 0, len(sp.Devs))
		for _, dn := range sp.Devs {
			du := org.ownerOrDefault(dn)
			if du.ID > 0 {
				devKeys = append(devKeys, strconv.FormatUint(uint64(du.ID), 10))
			}
		}
		devRaw, _ := json.Marshal(devKeys)
		_ = db.WithContext(ctx).Model(&m).Updates(map[string]any{
			"artifacts":          sp.Artifacts,
			"repo_id":            repoPtr,
			"subdirectory":       sp.Subdirectory,
			"fd_code":            sp.FDCode,
			"owner_id":           modOwner.ID,
			"related_developers": datatypes.JSON(devRaw),
		}).Error
		m.Artifacts = sp.Artifacts
		m.RepoID = repoPtr
		m.Subdirectory = sp.Subdirectory
		m.FDCode = sp.FDCode
		m.OwnerID = &modOwner.ID
		m.RelatedDevelopers = datatypes.JSON(devRaw)

		mProf, pErr := models.EnsureArchProfile(db.WithContext(ctx), productID, m, uid)
		if pErr != nil {
			return pErr
		}
		if mProf.ModuleKind != sp.Kind {
			if uErr := db.WithContext(ctx).Model(&mProf).Update("module_kind", sp.Kind).Error; uErr != nil {
				return uErr
			}
		}
		if seedBindings && sp.Kind == models.ModuleKindBusiness {
			for _, pCode := range sp.ProcCodes {
				ap, ok := procByCode[pCode]
				if !ok || ap.ID == 0 {
					continue
				}
				b := models.ModuleProcessBinding{
					ProductID:       productID,
					ModuleElementID: m.ID,
					ArchProcessID:   ap.ID,
					BindingSource:   models.BindingSourceManual,
					CreatedBy:       uid,
				}
				_ = db.WithContext(ctx).Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
					DoNothing: true,
				}).Create(&b).Error
			}
		}
		modByCode[sp.Code] = m
		summary.ModulesUpserted++
	}

	// 多实现服务契约: demo.payment.PaymentService
	payLib := modByCode["SBX_PAYMENT_LIB"]
	var payContract models.ServiceContract
	scErr := db.WithContext(ctx).Where("product_id = ? AND service_name = ?", productID, "demo.payment.PaymentService").First(&payContract).Error
	if errors.Is(scErr, gorm.ErrRecordNotFound) {
		payContract = models.ServiceContract{
			ProductID:        productID,
			ServiceName:      "demo.payment.PaymentService",
			DefinerElementID: payLib.ID,
			ProvideMode:      models.ContractProvideModeMultiImpl,
			ImplKeyLabel:     "支付渠道",
			Description:      "沙箱多实现支付契约：ALIPAY 与 WECHAT 双实现共享一份 .proto 定义",
			CreatedBy:        uid,
			UpdatedBy:        uid,
		}
		if cErr := db.WithContext(ctx).Create(&payContract).Error; cErr != nil {
			return fmt.Errorf("创建多实现服务契约失败: %w", cErr)
		}
	} else if scErr != nil {
		return scErr
	}

	isSandboxMod := func(modID *uint) bool {
		if modID == nil {
			return false
		}
		for _, m := range modByCode {
			if m.ID == *modID {
				return true
			}
		}
		return false
	}

	ensureSvc := func(modCode, svcName, protoSvcName, implKey string, contractID *uint64, customName bool) (*models.ModuleService, error) {
		mod := modByCode[modCode]
		var existing models.ModuleService
		err := db.WithContext(ctx).Where("product_id = ? AND service_name = ?", productID, svcName).First(&existing).Error
		if err == nil {
			if !isSandboxMod(existing.ModuleElementID) {
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("服务 %s 已被现有非沙箱模块 (id=%v) 认领，保留原归属", svcName, existing.ModuleElementID))
				return nil, nil
			}
			return &existing, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		modID := mod.ID
		ms := models.ModuleService{
			ProductID:            productID,
			ModuleElementID:      &modID,
			ContractID:           contractID,
			ServiceName:          svcName,
			ProtoServiceName:     protoSvcName,
			ImplKey:              implKey,
			IsCustomServiceName:  customName,
			Source:               models.ServiceSourceManual,
			ProtoMatchConfidence: models.ProtoMatchConfExact,
			CreatedBy:            uid,
		}
		if cErr := db.WithContext(ctx).Create(&ms).Error; cErr != nil {
			return nil, fmt.Errorf("创建模块服务 %s 失败: %w", svcName, cErr)
		}
		summary.ServicesUpserted++
		return &ms, nil
	}

	if _, err := ensureSvc("SBX_ORDER_CORE", "OrderService-OrderService", "demo.order.OrderService", "", nil, false); err != nil {
		return err
	}
	accSvc, err := ensureSvc("SBX_ACCOUNT_CORE", "AccountService-AccountService", "demo.account.AccountService", "", nil, false)
	if err != nil {
		return err
	}
	invSvc, err := ensureSvc("SBX_INVENTORY_CORE", "InventoryService-InventoryService", "demo.inventory.InventoryService", "", nil, false)
	if err != nil {
		return err
	}
	if payContract.ID > 0 {
		if _, err := ensureSvc("SBX_PAYMENT_ALIPAY", "PaymentService-Alipay", "demo.payment.PaymentService", "Alipay", &payContract.ID, true); err != nil {
			return err
		}
		if _, err := ensureSvc("SBX_PAYMENT_WECHAT", "PaymentService-WeChat", "demo.payment.PaymentService", "WeChat", &payContract.ID, true); err != nil {
			return err
		}
	}

	// 依赖关系：SBX_ORDER_CORE -> Account / Inventory / PaymentService(MULTI_IMPL)
	orderMod := modByCode["SBX_ORDER_CORE"]
	if accSvc != nil {
		accModID := modByCode["SBX_ACCOUNT_CORE"].ID
		var cnt int64
		_ = db.WithContext(ctx).Model(&models.ModuleDependency{}).
			Where("consumer_element_id = ? AND service_id = ?", orderMod.ID, accSvc.ID).Count(&cnt).Error
		if cnt == 0 {
			_ = db.WithContext(ctx).Create(&models.ModuleDependency{
				ProductID:         productID,
				ConsumerElementID: orderMod.ID,
				ServiceID:         &accSvc.ID,
				ProviderElementID: &accModID,
				Description:       "下单扣减与余额查询",
				CreatedBy:         uid,
			}).Error
		}
	}
	if invSvc != nil {
		invModID := modByCode["SBX_INVENTORY_CORE"].ID
		var cnt int64
		_ = db.WithContext(ctx).Model(&models.ModuleDependency{}).
			Where("consumer_element_id = ? AND service_id = ?", orderMod.ID, invSvc.ID).Count(&cnt).Error
		if cnt == 0 {
			_ = db.WithContext(ctx).Create(&models.ModuleDependency{
				ProductID:         productID,
				ConsumerElementID: orderMod.ID,
				ServiceID:         &invSvc.ID,
				ProviderElementID: &invModID,
				Description:       "TCC 库存锁扣与补偿释放",
				CreatedBy:         uid,
			}).Error
		}
	}
	if payContract.ID > 0 && isSandboxMod(&payContract.DefinerElementID) {
		var cnt int64
		_ = db.WithContext(ctx).Model(&models.ModuleDependency{}).
			Where("consumer_element_id = ? AND contract_id = ?", orderMod.ID, payContract.ID).Count(&cnt).Error
		if cnt == 0 {
			_ = db.WithContext(ctx).Create(&models.ModuleDependency{
				ProductID:         productID,
				ConsumerElementID: orderMod.ID,
				ContractID:        &payContract.ID,
				Description:       "按支付渠道路由至 ALIPAY / WECHAT 多实现",
				CreatedBy:         uid,
			}).Error
		}
	}

	return nil
}

func seedSandboxVocab(ctx context.Context, db *gorm.DB, uid uint, summary *SeedSummary) error {
	terms := []struct {
		Term   string
		DescEn string
		DescZh string
	}{
		{"order", "Order domain identifier", "订单实体"},
		{"sku", "Stock Keeping Unit", "商品库存编码"},
		{"cents", "Monetary amount in cents", "金额分单位"},
		{"audit", "Trace and audit metadata", "全链路审计头"},
		{"stage", "Wafer stage motion axis", "晶圆运动台"},
		{"optics", "Optical alignment module", "光学对准"},
	}
	for _, t := range terms {
		var existing models.VocabularyTerm
		err := db.WithContext(ctx).Where("term = ?", t.Term).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			rec := models.VocabularyTerm{
				Term:          t.Term,
				DescriptionEn: t.DescEn,
				DescriptionZh: t.DescZh,
				Aliases:       datatypes.JSON([]byte("[]")),
				SimilarTerms:  datatypes.JSON([]byte("[]")),
				Domain:        SandboxVocabDomain,
				Source:        models.VocabSourceManual,
				IsApproved:    true,
				CreatedBy:     uid,
			}
			if cErr := db.WithContext(ctx).Create(&rec).Error; cErr != nil {
				return fmt.Errorf("创建词库词条 %s 失败: %w", t.Term, cErr)
			}
			summary.VocabTermsUpserted++
		} else if err != nil {
			return err
		}
	}
	return nil
}

var sandboxExcludeGlobs = []string{
	"**/alpha/**",
	"**/beta/**",
	"**/m1/**",
	"**/m2/**",
	"**/m3/**",
}

func mergeSandboxGovernanceConfig(ctx context.Context, db *gorm.DB, productID uint) error {
	ver, err := models.ResolveProductVersion(db.WithContext(ctx), productID, 0, true)
	if err != nil {
		return err
	}
	return models.WithPool(db, productID, ver.ID, func(tx *gorm.DB) error {
		snap, lErr := gitclient.LoadActiveGovernanceConfigForProduct(ctx, tx, productID)
		if lErr != nil {
			return lErr
		}
		doc := snap.Doc
		if doc.Repos == nil {
			doc.Repos = map[string]gitclient.RepoGovernanceSpec{}
		}

		const pinnedBase = SandboxCacheSubdir + "/ecom/sandbox-common-base/include"
		hasBase := false
		for _, s := range doc.Global.SharedBaseSources {
			if strings.TrimSpace(s.PathHint) == pinnedBase {
				hasBase = true
				break
			}
		}
		if !hasBase {
			doc.Global.SharedBaseSources = append(doc.Global.SharedBaseSources, gitclient.SharedBaseSourceSpec{
				PathHint: pinnedBase,
				Priority: 1,
			})
		}

		doc.Global.ExcludeSubsystems = appendUniqueStr(doc.Global.ExcludeSubsystems, "SBX-3M")
		for _, g := range sandboxExcludeGlobs {
			doc.Global.ExcludeGlobs = appendUniqueStr(doc.Global.ExcludeGlobs, g)
		}

		var invRepo models.GitRepo
		invSpec := doc.Repos["sandbox-inventory-svc"]
		if fErr := tx.WithContext(ctx).Where("name = ?", "sandbox-inventory-svc").First(&invRepo).Error; fErr == nil {
			invSpec.PlatformRepoID = invRepo.PlatformRepoID
		}
		invSpec.StripPrefixes = []string{"server/pg/proto/"}
		doc.Repos["sandbox-inventory-svc"] = invSpec

		_, _, _, saveErr := gitclient.SaveGovernanceConfigForProduct(ctx, tx, productID, doc, "proto-sandbox")
		return saveErr
	})
}

// CleanSandboxDB 严格按沙箱命名空间（sandbox-* / SBX_* / sbx-* / SANDBOX_DEMO）清理数据库与本地缓存。
func CleanSandboxDB(ctx context.Context, db *gorm.DB, codesDir, protosDir string) (*CleanSummary, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	summary := &CleanSummary{}

	var sbxProduct models.PlatformArchElement
	if err := db.WithContext(ctx).Where("type = ? AND identifier = ?", models.ArchElemTypeProduct, "SANDBOX_DEMO").Limit(1).Find(&sbxProduct).Error; err != nil {
		return nil, err
	}
	var platIDs, gitRepoIDs, bundleIDs, schemaIDs []uint64
	if err := db.WithContext(ctx).Model(&models.Repository{}).Where("url LIKE ?", SandboxURLPrefix+"%").Pluck("id", &platIDs).Error; err != nil {
		return nil, err
	}
	if sbxProduct.ID != 0 {
		for _, item := range []struct {
			model any
			ids   *[]uint64
		}{
			{&models.GitRepo{}, &gitRepoIDs},
			{&models.GitProtoBundle{}, &bundleIDs},
			{&models.ProtoSchema{}, &schemaIDs},
		} {
			if err := db.WithContext(ctx).Model(item.model).Where("product_id = ?", sbxProduct.ID).Pluck("id", item.ids).Error; err != nil {
				return nil, err
			}
		}
	}

	var mrRunIDs []uint64
	if len(gitRepoIDs) > 0 {
		_ = db.WithContext(ctx).Model(&models.MRCheckRun{}).Where("git_repo_id IN ?", gitRepoIDs).Pluck("id", &mrRunIDs).Error
	}

	reportIDSet := make(map[uint64]struct{})
	addReportIDs := func(ids []uint64) {
		for _, id := range ids {
			reportIDSet[id] = struct{}{}
		}
	}
	if len(gitRepoIDs) > 0 {
		var rIDs []uint64
		_ = db.WithContext(ctx).Model(&models.CheckReport{}).Where("git_repo_id IN ?", gitRepoIDs).Pluck("id", &rIDs).Error
		addReportIDs(rIDs)
	}
	if len(bundleIDs) > 0 {
		var rIDs []uint64
		_ = db.WithContext(ctx).Model(&models.CheckReport{}).Where("bundle_id IN ?", bundleIDs).Pluck("id", &rIDs).Error
		addReportIDs(rIDs)
	}
	if len(schemaIDs) > 0 {
		var rIDs []uint64
		_ = db.WithContext(ctx).Model(&models.CheckReport{}).Where("schema_id IN ?", schemaIDs).Pluck("id", &rIDs).Error
		addReportIDs(rIDs)
	}
	if len(mrRunIDs) > 0 {
		var rIDs []uint64
		_ = db.WithContext(ctx).Model(&models.CheckReport{}).Where("mr_check_run_id IN ?", mrRunIDs).Pluck("id", &rIDs).Error
		addReportIDs(rIDs)
	}
	reportIDs := make([]uint64, 0, len(reportIDSet))
	for id := range reportIDSet {
		reportIDs = append(reportIDs, id)
	}

	var protoFileIDs []uint64
	if len(gitRepoIDs) > 0 {
		_ = db.WithContext(ctx).Model(&models.ProtoFile{}).Where("git_repo_id IN ?", gitRepoIDs).Pluck("id", &protoFileIDs).Error
	}

	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(mrRunIDs) > 0 {
			if err := tx.Where("source_type = ? AND source_id IN ?", models.NotifSourceMRCheckRun, mrRunIDs).Delete(&models.Notification{}).Error; err != nil {
				return err
			}
		}
		if len(schemaIDs) > 0 {
			if err := tx.Where("source_type = ? AND source_id IN ?", models.NotifSourceProtoSchema, schemaIDs).Delete(&models.Notification{}).Error; err != nil {
				return err
			}
		}
		if len(reportIDs) > 0 {
			if err := tx.Where("source_type = ? AND source_id IN ?", models.NotifSourceCheckReport, reportIDs).Delete(&models.Notification{}).Error; err != nil {
				return err
			}
		}
		if len(mrRunIDs) > 0 {
			if err := tx.Where("id IN ?", mrRunIDs).Delete(&models.MRCheckRun{}).Error; err != nil {
				return err
			}
		}
		if len(reportIDs) > 0 {
			if err := tx.Where("report_id IN ?", reportIDs).Delete(&models.CheckViolation{}).Error; err != nil {
				return err
			}
			if err := tx.Where("id IN ?", reportIDs).Delete(&models.CheckReport{}).Error; err != nil {
				return err
			}
		}
		if len(schemaIDs) > 0 {
			if err := tx.Where("schema_id IN ?", schemaIDs).Delete(&models.ProtoDocSymbol{}).Error; err != nil {
				return err
			}
			if err := tx.Where("schema_id IN ?", schemaIDs).Delete(&models.ProtoOperation{}).Error; err != nil {
				return err
			}
		}
		if len(protoFileIDs) > 0 {
			if err := tx.Where("proto_file_id IN ?", protoFileIDs).Delete(&models.ProtoFileVersion{}).Error; err != nil {
				return err
			}
		}
		if len(bundleIDs) > 0 {
			if err := tx.Where("owner_bundle_id IN ?", bundleIDs).Delete(&models.ProtoImportOwner{}).Error; err != nil {
				return err
			}
		}
		if len(gitRepoIDs) > 0 {
			if err := tx.Where("git_repo_id IN ?", gitRepoIDs).Delete(&models.ProtoFile{}).Error; err != nil {
				return err
			}
			if err := tx.Where("git_repo_id IN ?", gitRepoIDs).Delete(&models.GitProtoBundle{}).Error; err != nil {
				return err
			}
		}
		if len(schemaIDs) > 0 {
			res := tx.Where("id IN ?", schemaIDs).Delete(&models.ProtoSchema{})
			if res.Error != nil {
				return res.Error
			}
			summary.SchemasDeleted = res.RowsAffected
		}
		if len(gitRepoIDs) > 0 {
			res := tx.Where("id IN ?", gitRepoIDs).Delete(&models.GitRepo{})
			if res.Error != nil {
				return res.Error
			}
			summary.GitReposDeleted = res.RowsAffected
		}
		if len(platIDs) > 0 {
			res := tx.Where("id IN ?", platIDs).Delete(&models.Repository{})
			if res.Error != nil {
				return res.Error
			}
			summary.RepositoriesDeleted = res.RowsAffected
		}

		// 清理沙箱架构与产物绑定实体 (SANDBOX_DEMO / SBX_* / sbx-*)，严禁越界影响其他产品
		if sbxProduct.ID > 0 {
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.AttributionJob{}).Error
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ProductCIToken{}).Error
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.Notification{}).Error
			_ = tx.Where("setting_key LIKE ?", fmt.Sprintf("product.%d.%%", sbxProduct.ID)).Delete(&models.ModuleSetting{}).Error
			var agIDs []uint64
			_ = tx.Model(&models.Agent{}).Where("product_id = ?", sbxProduct.ID).Pluck("id", &agIDs).Error
			if len(agIDs) > 0 {
				var pIDs []uint64
				_ = tx.Model(&models.Process{}).Where("agent_id IN ?", agIDs).Pluck("id", &pIDs).Error
				if len(pIDs) > 0 {
					_ = tx.Where("process_id IN ?", pIDs).Delete(&models.ServicePlacement{}).Error
					_ = tx.Where("consumer_process_id IN ? OR provider_process_id IN ?", pIDs, pIDs).Delete(&models.ProcessDependency{}).Error
				}
				_ = tx.Where("agent_id IN ?", agIDs).Delete(&models.DiscoverySnapshot{}).Error
				_ = tx.Where("agent_id IN ?", agIDs).Delete(&models.Process{}).Error
				_ = tx.Where("id IN ?", agIDs).Delete(&models.Agent{}).Error
			}
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ModuleProcessBinding{}).Error
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ModuleDependency{}).Error
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ModuleService{}).Error
			_ = tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ServiceContract{}).Error
			if err := tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ArchProcess{}).Error; err != nil {
				return err
			}
			if err := tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ArchProcessGroup{}).Error; err != nil {
				return err
			}
			// 按外键顺序清理 SANDBOX_DEMO 的多版本契约池资产与版本配置
			if err := tx.Where("report_id IN (?)", tx.Model(&models.CheckReport{}).Select("id").Where("product_id = ?", sbxProduct.ID)).Delete(&models.CheckViolation{}).Error; err != nil {
				return err
			}
			if err := tx.Where("proto_file_id IN (?)", tx.Model(&models.ProtoFile{}).Select("id").Where("git_repo_id IN (?)", tx.Model(&models.GitRepo{}).Select("id").Where("product_id = ?", sbxProduct.ID))).Delete(&models.ProtoFileVersion{}).Error; err != nil {
				return err
			}
			if err := tx.Where("git_repo_id IN (?)", tx.Model(&models.GitRepo{}).Select("id").Where("product_id = ?", sbxProduct.ID)).Delete(&models.ProtoFile{}).Error; err != nil {
				return err
			}
			if err := tx.Where("schema_id IN (?)", tx.Model(&models.ProtoSchema{}).Select("id").Where("product_id = ?", sbxProduct.ID)).Delete(&models.ProtoDocSymbol{}).Error; err != nil {
				return err
			}
			for _, m := range []any{
				&models.ContractCandidate{},
				&models.ProtoGovernanceConfig{},
				&models.ProtoPipelineRun{},
				&models.ProtoPublishRun{},
				&models.ProtoPoolReconcileRun{},
				&models.ProtoSyncJob{},
				&models.BreakingChangeEvent{},
				&models.RemediationPlan{},
				&models.CIGateRun{},
				&models.MRCheckRun{},
				&models.CheckReport{},
				&models.ProtoImportOwner{},
				&models.ProtoOperation{},
				&models.GitProtoBundle{},
				&models.ProtoSchema{},
				&models.GitRepo{},
			} {
				if err := tx.Where("product_id = ?", sbxProduct.ID).Delete(m).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("version_id IN (?)", tx.Model(&models.ProductVersion{}).Select("id").Where("product_id = ?", sbxProduct.ID)).Delete(&models.VersionRepoOverride{}).Error; err != nil {
				return err
			}
			if err := tx.Where("product_id = ?", sbxProduct.ID).Delete(&models.ProductVersion{}).Error; err != nil {
				return err
			}
		}
		var sbxModIDs []uint
		var sbxOtherElemIDs []uint
		if sbxProduct.ID > 0 {
			levels := [][]uint{{sbxProduct.ID}}
			frontier := []uint{sbxProduct.ID}
			for len(frontier) > 0 {
				var children []uint
				if err := tx.Model(&models.PlatformArchElement{}).Where("parent_id IN ?", frontier).Pluck("id", &children).Error; err != nil {
					return err
				}
				if len(children) == 0 {
					break
				}
				levels = append(levels, children)
				frontier = children
			}
			var allSubtreeIDs []uint
			for _, lvl := range levels {
				allSubtreeIDs = append(allSubtreeIDs, lvl...)
			}
			if len(allSubtreeIDs) > 0 {
				_ = tx.Model(&models.PlatformArchElement{}).
					Where("id IN ? AND type = ?", allSubtreeIDs, models.ArchElemTypeModule).
					Pluck("id", &sbxModIDs).Error
				_ = tx.Model(&models.PlatformArchElement{}).
					Where("id IN ? AND type <> ?", allSubtreeIDs, models.ArchElemTypeModule).
					Pluck("id", &sbxOtherElemIDs).Error
			}
		}
		if len(sbxModIDs) > 0 {
			if err := tx.Where("consumer_element_id IN ? OR provider_element_id IN ?", sbxModIDs, sbxModIDs).Delete(&models.ModuleDependency{}).Error; err != nil {
				return err
			}
			if err := tx.Where("module_element_id IN ?", sbxModIDs).Delete(&models.ModuleProcessBinding{}).Error; err != nil {
				return err
			}
			if err := tx.Where("module_element_id IN ?", sbxModIDs).Delete(&models.ModuleService{}).Error; err != nil {
				return err
			}
			var contractIDs []uint64
			_ = tx.Model(&models.ServiceContract{}).Where("definer_element_id IN ?", sbxModIDs).Pluck("id", &contractIDs).Error
			if len(contractIDs) > 0 {
				if err := tx.Where("contract_id IN ?", contractIDs).Delete(&models.ModuleDependency{}).Error; err != nil {
					return err
				}
				if err := tx.Where("contract_id IN ?", contractIDs).Delete(&models.ModuleService{}).Error; err != nil {
					return err
				}
				if err := tx.Where("id IN ?", contractIDs).Delete(&models.ServiceContract{}).Error; err != nil {
					return err
				}
			}
			_ = tx.Where("arch_element_id IN ?", sbxModIDs).Delete(&models.ArchProfile{}).Error
			res := tx.Where("id IN ?", sbxModIDs).Delete(&models.PlatformArchElement{})
			if res.Error != nil {
				return res.Error
			}
			summary.ArchModulesDeleted = res.RowsAffected
		}
		if len(sbxOtherElemIDs) > 0 {
			_ = tx.Where("arch_element_id IN ?", sbxOtherElemIDs).Delete(&models.ArchProfile{}).Error
			_ = tx.Where("type = ? AND id IN ?", models.ArchElemTypeGroup, sbxOtherElemIDs).Delete(&models.PlatformArchElement{}).Error
			_ = tx.Where("type = ? AND id IN ?", models.ArchElemTypeSubsystem, sbxOtherElemIDs).Delete(&models.PlatformArchElement{}).Error
			_ = tx.Where("type = ? AND id IN ?", models.ArchElemTypeProduct, sbxOtherElemIDs).Delete(&models.PlatformArchElement{}).Error
		}
		if err := tx.Where("code LIKE ?", "sbx-%").Delete(&models.ArchProcess{}).Error; err != nil {
			return err
		}
		if err := tx.Where("code LIKE ?", "SBX_%").Delete(&models.ArchProcessGroup{}).Error; err != nil {
			return err
		}

		vRes := tx.Where("domain = ?", SandboxVocabDomain).Delete(&models.VocabularyTerm{})
		if vRes.Error != nil {
			return vRes.Error
		}
		summary.VocabDeleted = vRes.RowsAffected
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	// 清理本地共享缓存中的沙箱目录与死软链
	if strings.TrimSpace(codesDir) != "" {
		absCodes, err := filepath.Abs(filepath.Clean(codesDir))
		if err == nil {
			sandboxDir := filepath.Join(absCodes, SandboxCacheSubdir)
			if _, sErr := os.Stat(sandboxDir); sErr == nil {
				if rmErr := os.RemoveAll(sandboxDir); rmErr == nil {
					summary.CacheRemoved = true
				}
			}
		}
	}
	if sbxProduct.ID != 0 && strings.TrimSpace(protosDir) != "" {
		dir := (config.StorageSection{ProtosDir: protosDir}).GetProductProtosDir(sbxProduct.ID)
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
	}
	return summary, nil
}

func appendUniqueStr(slice []string, item string) []string {
	for _, s := range slice {
		if s == item {
			return slice
		}
	}
	return append(slice, item)
}
