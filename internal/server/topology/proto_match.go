package topology

import (
	"context"
	"sort"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

// ProtoMatchResult 描述统一四级 .pb 契约撮合的单次判定结果
type ProtoMatchResult struct {
	MatchedName        string
	SuggestedName      string
	Confidence         string   // EXACT | HEURISTIC | FINGERPRINT | NONE
	ConflictCandidates []string // 多包同名短名冲突候选列表（已排序）
}

// ProtoMatchIndex 面向目录批量撮合与现网实时发现的只读内存索引
type ProtoMatchIndex struct {
	exactSet        map[string]bool
	shortToServices map[string][]string
	protoOpSets     map[string]map[string]bool
}

// BuildProtoMatchIndex 根据已激活的 ProtoOperation 构建四级撮合索引
func BuildProtoMatchIndex(activeOps []models.ProtoOperation) *ProtoMatchIndex {
	exactSet := make(map[string]bool)
	shortSets := make(map[string]map[string]bool)
	protoOpSets := make(map[string]map[string]bool)

	for _, op := range activeOps {
		svc := strings.TrimSpace(op.ServiceName)
		if svc == "" {
			continue
		}
		exactSet[svc] = true

		short := strings.TrimSpace(op.ProtoService)
		if short == "" {
			if dotIdx := strings.LastIndexByte(svc, '.'); dotIdx >= 0 && dotIdx+1 < len(svc) {
				short = svc[dotIdx+1:]
			} else {
				short = svc
			}
		}
		if short != "" {
			if shortSets[short] == nil {
				shortSets[short] = make(map[string]bool)
			}
			shortSets[short][svc] = true
		}

		if protoOpSets[svc] == nil {
			protoOpSets[svc] = make(map[string]bool)
		}
		if opName := strings.TrimSpace(op.Operation); opName != "" {
			protoOpSets[svc][opName] = true
		}
	}

	shortToServices := make(map[string][]string, len(shortSets))
	for short, fullSet := range shortSets {
		list := make([]string, 0, len(fullSet))
		for full := range fullSet {
			list = append(list, full)
		}
		sort.Strings(list)
		shortToServices[short] = list
	}

	return &ProtoMatchIndex{
		exactSet:        exactSet,
		shortToServices: shortToServices,
		protoOpSets:     protoOpSets,
	}
}

// Match 按 ADR-34 四级规则执行运行期服务名到 .pb 全限定契约名的撮合：
// Tier 1a 全名直中 (EXACT)
// Tier 1b 全限定前缀直中 (EXACT)
// Tier 1c 无 package 短名唯一直中 (EXACT) 与多包同名短名冲突护栏
// Tier 2 DOPRA 31B 截断前缀唯一匹配 (HEURISTIC)
// Tier 3 方法指纹 >= 80% 唯一命中 (FINGERPRINT)
func (idx *ProtoMatchIndex) Match(serviceName string, recOps map[string]bool) ProtoMatchResult {
	if idx == nil {
		return ProtoMatchResult{Confidence: models.ProtoMatchConfNone}
	}
	parsed := agentproto.ParseRuntimeServiceName(serviceName)
	if parsed.Normalized == "" {
		return ProtoMatchResult{Confidence: models.ProtoMatchConfNone}
	}

	// Tier 1a: 全名直中
	trimmed := strings.TrimSpace(serviceName)
	if idx.exactSet[trimmed] {
		return ProtoMatchResult{
			MatchedName: trimmed,
			Confidence:  models.ProtoMatchConfExact,
		}
	}
	if idx.exactSet[parsed.Normalized] {
		return ProtoMatchResult{
			MatchedName: parsed.Normalized,
			Confidence:  models.ProtoMatchConfExact,
		}
	}

	// Tier 1b: 带 package 全限定前缀直中
	if parsed.HasInstanceSuffix && parsed.IsFullProtoFormat && idx.exactSet[parsed.BaseServiceName] {
		return ProtoMatchResult{
			MatchedName: parsed.BaseServiceName,
			Confidence:  models.ProtoMatchConfExact,
		}
	}

	// Tier 1c: 无 package 短名唯一直中 & 多包同名短名冲突护栏
	if !parsed.IsFullProtoFormat && parsed.BaseServiceName != "" {
		matches := idx.shortToServices[parsed.BaseServiceName]
		if len(matches) == 1 {
			return ProtoMatchResult{
				MatchedName: matches[0],
				Confidence:  models.ProtoMatchConfExact,
			}
		}
		if len(matches) > 1 {
			candidates := append([]string(nil), matches...)
			if len(recOps) > 0 {
				subsetOpSets := make(map[string]map[string]bool, len(matches))
				for _, m := range matches {
					if opSet, ok := idx.protoOpSets[m]; ok {
						subsetOpSets[m] = opSet
					}
				}
				if sug := matchFingerprintProtoService(recOps, subsetOpSets); sug != "" {
					return ProtoMatchResult{
						SuggestedName:      sug,
						Confidence:         models.ProtoMatchConfFingerprint,
						ConflictCandidates: candidates,
					}
				}
			}
			return ProtoMatchResult{
				Confidence:         models.ProtoMatchConfNone,
				ConflictCandidates: candidates,
			}
		}
	}

	// Tier 2: DOPRA 31B 截断前缀启发（仅针对 31B 截断前缀且唯一命中）
	if !parsed.IsFullProtoFormat && len(parsed.BaseServiceName) == 31 {
		prefixHits := make(map[string]bool)
		for shortName, fullList := range idx.shortToServices {
			if strings.HasPrefix(shortName, parsed.BaseServiceName) {
				for _, full := range fullList {
					prefixHits[full] = true
				}
			}
		}
		if len(prefixHits) == 1 {
			for hit := range prefixHits {
				return ProtoMatchResult{
					SuggestedName: hit,
					Confidence:    models.ProtoMatchConfHeuristic,
				}
			}
		}
	}

	// Tier 3: 方法指纹（覆盖 >= 80% 且全局唯一）
	if len(recOps) > 0 {
		if sug := matchFingerprintProtoService(recOps, idx.protoOpSets); sug != "" {
			return ProtoMatchResult{
				SuggestedName: sug,
				Confidence:    models.ProtoMatchConfFingerprint,
			}
		}
	}

	return ProtoMatchResult{Confidence: models.ProtoMatchConfNone}
}

func matchFingerprintProtoService(recOps map[string]bool, protoOpSets map[string]map[string]bool) string {
	var hits []string
	for protoSvc, opSet := range protoOpSets {
		if len(opSet) == 0 {
			continue
		}
		matched := 0
		for op := range opSet {
			if recOps[op] {
				matched++
			}
		}
		coverage := float64(matched) / float64(len(opSet))
		if coverage >= 0.80 {
			hits = append(hits, protoSvc)
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return ""
}

// ExpandProtoToRuntimeServiceNames 将输入的 .pb 全限定契约名或服务名展开为关联的运行期实例服务名集合 (ADR-34 G-16/G-17)
func ExpandProtoToRuntimeServiceNames(ctx context.Context, db *gorm.DB, rawName string) ([]string, error) {
	return ExpandProtoToRuntimeServiceNamesForProduct(ctx, db, 0, rawName)
}

// ExpandProtoToRuntimeServiceNamesForProduct 按 product_id 展开关联运行期实例服务名集合。
func ExpandProtoToRuntimeServiceNamesForProduct(ctx context.Context, db *gorm.DB, productID uint, rawName string) ([]string, error) {
	trimmed := strings.TrimSpace(rawName)
	if trimmed == "" {
		return nil, nil
	}

	nameSet := map[string]struct{}{
		trimmed: {},
	}
	baseKeys := []string{trimmed}
	if norm := StripCSGPIDSuffix(trimmed); norm != "" && norm != trimmed {
		nameSet[norm] = struct{}{}
		baseKeys = append(baseKeys, norm)
	}
	if db == nil {
		out := make([]string, 0, len(nameSet))
		for k := range nameSet {
			out = append(out, k)
		}
		sort.Strings(out)
		return out, nil
	}

	var contractIDs []uint64
	cq := db.WithContext(ctx).Model(&models.ServiceContract{}).Where("service_name IN ?", baseKeys)
	if productID > 0 {
		cq = cq.Where("product_id = ?", productID)
	}
	if err := cq.Pluck("id", &contractIDs).Error; err != nil {
		return nil, err
	}

	q := db.WithContext(ctx).Model(&models.ModuleService{})
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if len(contractIDs) > 0 {
		q = q.Where("proto_service_name IN ? OR service_name IN ? OR contract_id IN ?", baseKeys, baseKeys, contractIDs)
	} else {
		q = q.Where("proto_service_name IN ? OR service_name IN ?", baseKeys, baseKeys)
	}

	var svcs []models.ModuleService
	if err := q.Select("service_name, proto_service_name").Find(&svcs).Error; err != nil {
		return nil, err
	}
	for _, s := range svcs {
		if n := strings.TrimSpace(s.ServiceName); n != "" {
			nameSet[n] = struct{}{}
			if stripped := StripCSGPIDSuffix(n); stripped != "" {
				nameSet[stripped] = struct{}{}
			}
		}
		if p := strings.TrimSpace(s.ProtoServiceName); p != "" {
			nameSet[p] = struct{}{}
		}
	}

	out := make([]string, 0, len(nameSet))
	for k := range nameSet {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}
