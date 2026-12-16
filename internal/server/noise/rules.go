package noise

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

const (
	// SettingKeyNoiseServiceRules 全局噪音服务通配规则配置键（contract_settings）
	SettingKeyNoiseServiceRules = "noise_service_rules"
)

// ProductNoiseSettingKey 返回产品专属噪音规则覆写配置键 (ADR-36 Q4)。
func ProductNoiseSettingKey(productID uint) string {
	if productID == 0 {
		return SettingKeyNoiseServiceRules
	}
	return fmt.Sprintf("product.%d.%s", productID, SettingKeyNoiseServiceRules)
}

// MarkedNoiseServiceDTO 服务台账中已标记为低关注/噪音的服务摘要
type MarkedNoiseServiceDTO struct {
	ID               uint64  `json:"id"`
	ServiceName      string  `json:"service_name"`
	ProtoServiceName string  `json:"proto_service_name,omitempty"`
	ModuleID         *uint64 `json:"module_id,omitempty"`
	ModuleName       string  `json:"module_name,omitempty"`
}

// NoiseRulePresetDTO 管理设置页推荐模板条目（仅展示，不自动写入数据库）
type NoiseRulePresetDTO struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Rules       []string `json:"rules"`
}

// EffectiveNoiseConfigDTO 团队双源噪音配置聚合视图
type EffectiveNoiseConfigDTO struct {
	ProductID       uint                    `json:"product_id"`
	GlobalRules     []string                `json:"global_rules"`
	ProductRules    []string                `json:"product_rules"`
	MarkedServices  []MarkedNoiseServiceDTO `json:"marked_services"`
	EffectiveRules  []string                `json:"effective_rules"`
	PresetTemplates []NoiseRulePresetDTO    `json:"preset_templates"`
}

// DefaultPresetTemplates 返回推荐模板，供管理员按需一键填入，避免默认通配误伤业务服务
func DefaultPresetTemplates() []NoiseRulePresetDTO {
	return []NoiseRulePresetDTO{
		{
			ID:          "logging",
			Name:        "日志类服务",
			Description: "匹配常见异步/集中式日志服务（如 *LogService*、*Logger*），避免误伤 LoginService",
			Rules:       []string{"*LogService*", "*Logger*"},
		},
		{
			ID:          "monitoring",
			Name:        "监控与指标上报",
			Description: "匹配监控采集、指标打点与遥测上报服务",
			Rules:       []string{"*MonitorService*", "*Metrics*", "*Telemetry*"},
		},
		{
			ID:          "heartbeat",
			Name:        "心跳与探活",
			Description: "匹配周期性心跳与健康检查方法",
			Rules:       []string{"*Heartbeat*", "*:Ping", "*:HealthCheck"},
		},
	}
}

// LoadEffectiveNoiseConfig 读取全局基线设置规则与台账标记（默认 product_id=0）
func LoadEffectiveNoiseConfig(ctx context.Context, db *gorm.DB) (*EffectiveNoiseConfigDTO, error) {
	return LoadEffectiveNoiseConfigForProduct(ctx, db, 0)
}

// LoadEffectiveNoiseConfigForProduct 读取平台基线 + 产品专属覆写（product.<id>.noise_service_rules）+ 本产品服务台账标记并合并生成 SSOT 生效规则
func LoadEffectiveNoiseConfigForProduct(ctx context.Context, db *gorm.DB, productID uint) (*EffectiveNoiseConfigDTO, error) {
	dto := &EffectiveNoiseConfigDTO{
		ProductID:       productID,
		GlobalRules:     []string{},
		ProductRules:    []string{},
		MarkedServices:  []MarkedNoiseServiceDTO{},
		EffectiveRules:  []string{},
		PresetTemplates: DefaultPresetTemplates(),
	}
	if db == nil {
		return dto, nil
	}

	var setting models.ModuleSetting
	if err := db.WithContext(ctx).Where("setting_key = ?", SettingKeyNoiseServiceRules).First(&setting).Error; err == nil {
		dto.GlobalRules = agentproto.ParseNoiseRulesText(setting.SettingVal)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("读取全局噪音规则失败: %w", err)
	}

	if productID > 0 {
		var prodSetting models.ModuleSetting
		if err := db.WithContext(ctx).Where("setting_key = ?", ProductNoiseSettingKey(productID)).First(&prodSetting).Error; err == nil {
			dto.ProductRules = agentproto.ParseNoiseRulesText(prodSetting.SettingVal)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("读取产品专属噪音规则失败: %w", err)
		}
	}

	var markedRows []models.ModuleService
	if err := db.WithContext(ctx).
		Where("product_id = ? AND is_noise_service = ?", productID, true).
		Order("id ASC").
		Find(&markedRows).Error; err != nil {
		return nil, fmt.Errorf("读取台账噪音服务标记失败: %w", err)
	}

	elemIDs := make([]uint, 0, len(markedRows))
	seenElem := make(map[uint]struct{}, len(markedRows))
	for _, svc := range markedRows {
		if svc.ModuleElementID != nil && *svc.ModuleElementID > 0 {
			if _, ok := seenElem[*svc.ModuleElementID]; !ok {
				seenElem[*svc.ModuleElementID] = struct{}{}
				elemIDs = append(elemIDs, *svc.ModuleElementID)
			}
		}
	}
	modNames := make(map[uint]string, len(elemIDs))
	if len(elemIDs) > 0 {
		var elems []models.PlatformArchElement
		if err := db.WithContext(ctx).Select("id", "identifier", "name_cn", "name_en").Where("id IN ?", elemIDs).Find(&elems).Error; err == nil {
			for _, el := range elems {
				modNames[el.ID] = el.DisplayName()
			}
		}
		var missing []uint
		for _, eid := range elemIDs {
			if _, ok := modNames[eid]; !ok {
				missing = append(missing, eid)
			}
		}
		if len(missing) > 0 {
			var profs []models.ArchProfile
			if err := db.WithContext(ctx).Select("arch_element_id", "cached_identifier", "cached_name").Where("arch_element_id IN ?", missing).Find(&profs).Error; err == nil {
				for _, p := range profs {
					n := strings.TrimSpace(p.CachedName)
					if n == "" {
						n = strings.TrimSpace(p.CachedIdentifier)
					}
					if n != "" {
						modNames[p.ArchElementID] = n + " (已移除)"
					}
				}
			}
		}
	}

	combined := make([]string, 0, len(dto.GlobalRules)+len(dto.ProductRules)+len(markedRows)*2)
	combined = append(combined, dto.GlobalRules...)
	combined = append(combined, dto.ProductRules...)

	for _, svc := range markedRows {
		modName := ""
		var modIDPtr *uint64
		if svc.ModuleElementID != nil && *svc.ModuleElementID > 0 {
			id64 := uint64(*svc.ModuleElementID)
			modIDPtr = &id64
			modName = modNames[*svc.ModuleElementID]
		}
		dto.MarkedServices = append(dto.MarkedServices, MarkedNoiseServiceDTO{
			ID:               svc.ID,
			ServiceName:      svc.ServiceName,
			ProtoServiceName: svc.ProtoServiceName,
			ModuleID:         modIDPtr,
			ModuleName:       modName,
		})
		if strings.TrimSpace(svc.ServiceName) != "" {
			combined = append(combined, strings.TrimSpace(svc.ServiceName))
		}
		if strings.TrimSpace(svc.ProtoServiceName) != "" {
			combined = append(combined, strings.TrimSpace(svc.ProtoServiceName))
		}
	}

	dto.EffectiveRules = agentproto.NormalizeNoiseRules(combined)
	return dto, nil
}

// AppendGlobalNoiseRule 校验并追加一条全局基线噪音规则（默认写入全局键）
func AppendGlobalNoiseRule(ctx context.Context, db *gorm.DB, rule, operator string) (*EffectiveNoiseConfigDTO, error) {
	return AppendNoiseRuleForProduct(ctx, db, 0, rule, operator)
}

// AppendNoiseRuleForProduct 按 productID 校验并追加一条噪音规则（productID=0 写入平台基线，>0 写入 product.<id>.noise_service_rules）
func AppendNoiseRuleForProduct(ctx context.Context, db *gorm.DB, productID uint, rule, operator string) (*EffectiveNoiseConfigDTO, error) {
	if db == nil {
		return nil, errors.New("数据库未就绪")
	}
	trimmed := strings.TrimSpace(rule)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil, errors.New("噪音规则不能为空")
	}
	if err := agentproto.ValidateNoiseRules([]string{trimmed}); err != nil {
		return nil, err
	}

	targetKey := ProductNoiseSettingKey(productID)
	desc := "全局低关注/噪音服务匹配规则（支持 * 通配与 Service:Operation）"
	if productID > 0 {
		desc = fmt.Sprintf("产品 #%d 专属低关注/噪音服务匹配规则（支持 * 通配与 Service:Operation）", productID)
	}

	var setting models.ModuleSetting
	err := db.WithContext(ctx).Where("setting_key = ?", targetKey).First(&setting).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("查询噪音规则失败: %w", err)
	}

	existing := agentproto.ParseNoiseRulesText(setting.SettingVal)
	merged := agentproto.NormalizeNoiseRules(append(existing, trimmed))
	if err := agentproto.ValidateNoiseRules(merged); err != nil {
		return nil, err
	}
	nextVal := strings.Join(merged, "\n")

	if errors.Is(err, gorm.ErrRecordNotFound) {
		setting = models.ModuleSetting{
			SettingKey:  targetKey,
			SettingVal:  nextVal,
			Description: desc,
			UpdatedBy:   operator,
		}
		if createErr := db.WithContext(ctx).Create(&setting).Error; createErr != nil {
			return nil, fmt.Errorf("保存噪音规则失败: %w", createErr)
		}
	} else {
		setting.SettingVal = nextVal
		if setting.Description == "" {
			setting.Description = desc
		}
		setting.UpdatedBy = operator
		if saveErr := db.WithContext(ctx).Save(&setting).Error; saveErr != nil {
			return nil, fmt.Errorf("更新噪音规则失败: %w", saveErr)
		}
	}

	return LoadEffectiveNoiseConfigForProduct(ctx, db, productID)
}

var sqlLikeReplacer = strings.NewReplacer(
	`\`, `\\`,
	`%`, `\%`,
	`_`, `\_`,
	`*`, `%`,
)

func globToSQLLike(pat string) string {
	return sqlLikeReplacer.Replace(strings.TrimSpace(pat))
}

// BuildNoiseSQLFilter 将归一化后的噪音规则列表编译为安全的 PostgreSQL 匹配子句（供平铺列表 SQL 过滤与计数复用）
func BuildNoiseSQLFilter(rules []string) (string, []interface{}) {
	normalized := agentproto.NormalizeNoiseRules(rules)
	if len(normalized) == 0 {
		return "", nil
	}

	clauses := make([]string, 0, len(normalized))
	args := make([]interface{}, 0, len(normalized)*3)

	const svcNormExpr = `(service_name ~ '^.+-[0-9]+-[0-9]+$' AND regexp_replace(service_name, '-[0-9]+$', '') ILIKE ? ESCAPE '\')`
	const svcBaseExpr = `(position('-' in service_name) > 1 AND position('-' in service_name) < length(service_name) AND split_part(service_name, '-', 1) ILIKE ? ESCAPE '\')`

	for _, rule := range normalized {
		svcPat := rule
		opPat := ""
		if idx := strings.Index(rule, ":"); idx >= 0 {
			svcPat = strings.TrimSpace(rule[:idx])
			opPat = strings.TrimSpace(rule[idx+1:])
		}
		if svcPat == "" {
			continue
		}
		svcLike := globToSQLLike(svcPat)
		isBareBase := !strings.Contains(svcPat, "-") && !strings.Contains(svcPat, "*")
		var svcClause string
		if isBareBase {
			svcClause = `(service_name ILIKE ? ESCAPE '\' OR ` + svcNormExpr + ` OR ` + svcBaseExpr + `)`
			args = append(args, svcLike, svcLike, svcLike)
		} else {
			svcClause = `(service_name ILIKE ? ESCAPE '\' OR ` + svcNormExpr + `)`
			args = append(args, svcLike, svcLike)
		}
		if opPat != "" {
			opLike := globToSQLLike(opPat)
			clauses = append(clauses, `(`+svcClause+` AND operation ILIKE ? ESCAPE '\')`)
			args = append(args, opLike)
		} else {
			clauses = append(clauses, svcClause)
		}
	}

	if len(clauses) == 0 {
		return "", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// NoiseDependencyConflictDTO 噪音规则与活跃静态架构依赖的冲突描述
type NoiseDependencyConflictDTO struct {
	Rule             string `json:"rule"`
	ServiceName      string `json:"service_name"`
	ProtoServiceName string `json:"proto_service_name,omitempty"`
	ConsumerCount    int64  `json:"consumer_count"`
}

// DetectNoiseRuleDependencyConflicts 校验给定噪音规则是否命中当前产品（或全局）的活跃静态架构依赖服务
func DetectNoiseRuleDependencyConflicts(ctx context.Context, db *gorm.DB, productID uint, rules []string) ([]NoiseDependencyConflictDTO, error) {
	normalized := agentproto.NormalizeNoiseRules(rules)
	if db == nil || len(normalized) == 0 {
		return nil, nil
	}

	var deps []models.ModuleDependency
	q := db.WithContext(ctx).
		Preload("Service").
		Preload("Contract").
		Where("service_id IS NOT NULL OR contract_id IS NOT NULL")
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if err := q.Find(&deps).Error; err != nil {
		return nil, fmt.Errorf("查询静态架构依赖失败: %w", err)
	}
	if len(deps) == 0 {
		return nil, nil
	}

	type depTarget struct {
		serviceName      string
		protoServiceName string
		consumers        map[uint]struct{}
	}
	targets := make(map[string]*depTarget)
	addTarget := func(svcName, protoName string, consumerID uint) {
		trimmed := strings.TrimSpace(svcName)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		t, ok := targets[key]
		if !ok {
			t = &depTarget{
				serviceName:      trimmed,
				protoServiceName: strings.TrimSpace(protoName),
				consumers:        make(map[uint]struct{}),
			}
			targets[key] = t
		} else if t.protoServiceName == "" && strings.TrimSpace(protoName) != "" {
			t.protoServiceName = strings.TrimSpace(protoName)
		}
		t.consumers[consumerID] = struct{}{}
	}

	for _, d := range deps {
		if d.Service != nil {
			addTarget(d.Service.ServiceName, d.Service.ProtoServiceName, d.ConsumerElementID)
		}
		if d.Contract != nil {
			addTarget(d.Contract.ServiceName, "", d.ConsumerElementID)
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	type conflictKey struct {
		rule    string
		svcName string
	}
	seen := make(map[conflictKey]struct{})
	var conflicts []NoiseDependencyConflictDTO
	for _, rule := range normalized {
		matcher := agentproto.NewNoiseMatcher([]string{rule})
		if matcher.Empty() {
			continue
		}
		for _, tgt := range targets {
			matched := matcher.Match(tgt.serviceName, "") || (tgt.protoServiceName != "" && matcher.Match(tgt.protoServiceName, ""))
			if !matched {
				continue
			}
			ck := conflictKey{rule: rule, svcName: strings.ToLower(tgt.serviceName)}
			if _, exists := seen[ck]; exists {
				continue
			}
			seen[ck] = struct{}{}
			conflicts = append(conflicts, NoiseDependencyConflictDTO{
				Rule:             rule,
				ServiceName:      tgt.serviceName,
				ProtoServiceName: tgt.protoServiceName,
				ConsumerCount:    int64(len(tgt.consumers)),
			})
		}
	}

	sort.Slice(conflicts, func(i, j int) bool {
		if conflicts[i].ConsumerCount != conflicts[j].ConsumerCount {
			return conflicts[i].ConsumerCount > conflicts[j].ConsumerCount
		}
		if conflicts[i].ServiceName != conflicts[j].ServiceName {
			return conflicts[i].ServiceName < conflicts[j].ServiceName
		}
		return conflicts[i].Rule < conflicts[j].Rule
	})
	return conflicts, nil
}
