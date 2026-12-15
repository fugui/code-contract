package remediation

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/internal/server/linter"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// GenerateRequest 控制按产品域生成 Wave 整改计划的入参。
type GenerateRequest struct {
	ProductID          uint
	Wave               string
	SubsystemElementID *uint
	GitRepoIDs         []uint64
	ForceRefresh       bool
	GeneratedBy        string
	Config             *config.Config
}

// GenerateResult 返回本次生成的计划清单、未归属跳过 ID 及分项统计。
type GenerateResult struct {
	OwnershipGaps            []OwnershipGap           `json:"ownership_gaps"`
	Plans                    []models.RemediationPlan `json:"plans"`
	SkippedUnassignedRepoIDs []uint64                 `json:"skipped_unassigned_repo_ids,omitempty"`
	TotalCandidateRepos      int                      `json:"total_candidate_repos"`
	CreatedCount             int                      `json:"created_count"`
	ReusedCount              int                      `json:"reused_count"`
	SkippedNoProtoCount      int                      `json:"skipped_no_proto_count"`
	SkippedCleanCount        int                      `json:"skipped_clean_count"`
}

func newPlanID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "remp_" + hex.EncodeToString(b)
}

func resolveProductProtosDir(cfg *config.Config, productID uint, versionID ...uint) string {
	if cfg == nil {
		cfg = &config.AppConfig
	}
	if productID > 0 {
		if len(versionID) > 0 {
			return cfg.Storage.GetVersionProtosDir(productID, versionID[0])
		}
		return cfg.Storage.GetProductProtosDir(productID)
	}
	return cfg.Storage.GetProtosDir()
}

// GeneratePlans 在当前产品树内按责任元素分别生成整改计划。
func GeneratePlans(ctx context.Context, db *gorm.DB, req GenerateRequest) (*GenerateResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ProductID == 0 {
		return nil, errors.New("product_id 不能为空")
	}
	wave := strings.ToUpper(strings.TrimSpace(req.Wave))
	if wave == "" {
		wave = models.RemediationWave1
	}
	if wave != models.RemediationWave1 {
		return nil, fmt.Errorf("当前仅开放 %s（L1 纯源码卫生），Wave 2/3 待后续波次开启", models.RemediationWave1)
	}

	var prod models.PlatformArchElement
	if err := db.WithContext(ctx).Where("id = ? AND type = ?", req.ProductID, models.ArchElemTypeProduct).First(&prod).Error; err != nil {
		return nil, fmt.Errorf("产品不存在: %w", err)
	}

	scope, err := models.LoadProductRepositories(db.WithContext(ctx), req.ProductID)
	if err != nil {
		return nil, err
	}
	ownership := topology.LoadProductOwnershipConfig(ctx, db, req.ProductID)
	var subsystemID uint
	if req.SubsystemElementID != nil {
		subsystemID = *req.SubsystemElementID
	}
	var repos []models.GitRepo
	q := db.WithContext(ctx).Where("product_id = ? AND platform_repo_id IN ? AND sync_enabled", req.ProductID, scope.IDs(subsystemID)).Order("id")
	if len(req.GitRepoIDs) > 0 {
		q = q.Where("id IN ?", req.GitRepoIDs)
	}
	if err := q.Find(&repos).Error; err != nil {
		return nil, err
	}

	result := &GenerateResult{
		Plans: make([]models.RemediationPlan, 0),
	}

	protosDir := resolveProductProtosDir(req.Config, req.ProductID, models.PoolID(db))
	now := time.Now().UTC()

	for _, repo := range repos {
		result.TotalCandidateRepos++
		groups, gaps, err := groupRepoFiles(db.WithContext(ctx), repo, scope[repo.PlatformRepoID], ownership.EffectiveAllowRepoRootFallback())
		if err != nil {
			return nil, err
		}
		if subsystemID == 0 {
			result.OwnershipGaps = append(result.OwnershipGaps, gaps...)
		}
		if len(groups) == 0 && len(gaps) == 0 {
			result.SkippedNoProtoCount++
			continue
		}
		before := len(result.Plans)
		hasRaw := false
		for _, g := range groups {
			if subsystemID != 0 && g.subsystemID != subsystemID {
				continue
			}
			existingActive, err := g.draft(db.WithContext(ctx), repo, wave)
			if err != nil {
				return nil, err
			}
			if existingActive.ID != 0 && !req.ForceRefresh {
				result.ReusedCount++
				result.Plans = append(result.Plans, existingActive)
				continue
			}
			rawFiles, fileMetaByPath, err := LoadRepoRawProtoFiles(ctx, db, protosDir, repo, g.files)
			if err != nil {
				return nil, err
			}
			if len(rawFiles) == 0 {
				continue
			}
			hasRaw = true

			filter := parseRepoNormalizeFilter(repo.RepoNormalizeConfigJSON)
			filePaths := make([]string, 0, len(rawFiles))
			for fp := range rawFiles {
				filePaths = append(filePaths, fp)
			}
			sort.Strings(filePaths)

			var allItems []ChangeItemDTO
			var allManual []ManualFindingDTO
			specSources := make([]linter.SourceInput, 0, len(filePaths))
			for _, fp := range filePaths {
				meta := fileMetaByPath[fp]
				ev := EvaluateFileWave1(repo.ID, fp, rawFiles[fp], meta.isUService, meta.quarantineReason, filter)
				allItems = append(allItems, ev.Items...)
				allManual = append(allManual, ev.ManualFindings...)

				if !isSilentSkipSource(rawFiles[fp], meta.isUService) && !filter.isFileExempt(fp) {
					srcBytes := ev.FinalBytes
					if len(srcBytes) == 0 {
						srcBytes = rawFiles[fp]
					}
					cat := meta.category
					if cat == "" {
						cat = "BUSINESS"
					}
					specSources = append(specSources, linter.SourceInput{
						ProtoFile: fp,
						Content:   normalizeProtoBytesForLinter(srcBytes),
						Category:  cat,
					})
				}
			}

			if len(specSources) > 0 {
				specFindings, specErr := EvaluateProtoSpecManualFindings(ctx, db, repo.ID, specSources, filter)
				if specErr != nil {
					return nil, specErr
				}
				allManual = append(allManual, specFindings...)
			}

			// 若没有任何 L1 可整改项且没有任何人工待办项，则无需创建空计划
			if len(allItems) == 0 && len(allManual) == 0 {
				continue
			}

			policy := PlanPolicy{
				BranchPrefix:          DefaultBranchPrefix,
				DriftAbortRatio:       DefaultDriftAbortRatio,
				RequireSyntaxCheck:    true,
				CommitMessageTemplate: DefaultCommitMsgTemplate,
			}
			policyBytes, _ := json.Marshal(policy)
			manualBytes, _ := json.Marshal(allManual)
			if len(allManual) == 0 {
				manualBytes = []byte("[]")
			}

			planID := newPlanID()
			expiresAt := now.Add(DefaultPlanExpiryDays * 24 * time.Hour)

			planRec := models.RemediationPlan{
				ProductID:          req.ProductID,
				ProductCode:        prod.Identifier,
				PlanID:             planID,
				GitRepoID:          repo.ID,
				PlatformRepoID:     repo.PlatformRepoID,
				RepoName:           repo.Name,
				RepoGitURL:         repo.RepoURL,
				Wave:               wave,
				Status:             models.RemediationStatusDraft,
				TotalItems:         len(allItems),
				L1Count:            len(allItems),
				ManualOnlyCount:    len(allManual),
				GeneratedBy:        strings.TrimSpace(req.GeneratedBy),
				GeneratedAt:        now,
				ExpiresAt:          expiresAt,
				PolicyJSON:         datatypes.JSON(policyBytes),
				FileTargetsJSON:    datatypes.JSON("[]"),
				ManualFindingsJSON: datatypes.JSON(manualBytes),
				PlanSnapshotJSON:   datatypes.JSON("{}"),
			}
			for _, mf := range allManual {
				if mf.RiskLevel == models.RemediationRiskL2BuildImpact {
					planRec.L2Count++
				} else {
					planRec.L3Count++
				}
			}

			err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if cErr := g.create(tx, repo, &planRec); cErr != nil {
					return cErr
				}
				if len(allItems) > 0 {
					dbItems := make([]models.RemediationItem, 0, len(allItems))
					for _, dto := range allItems {
						ruleOpBytes := []byte("{}")
						if dto.RuleOp != nil {
							ruleOpBytes, _ = json.Marshal(dto.RuleOp)
						}
						ls, le := 1, 1
						if dto.LineRange != nil {
							ls = dto.LineRange.Start
							le = dto.LineRange.End
						}
						dbItems = append(dbItems, models.RemediationItem{
							PlanRecordID: planRec.ID,
							PlanID:       planRec.PlanID,
							ItemID:       dto.ItemID,
							RuleID:       dto.RuleID,
							RiskLevel:    dto.RiskLevel,
							AutoFixable:  dto.AutoFixable,
							FilePath:     dto.FilePath,
							FileBlobSHA:  dto.FileBlobSHA,
							ApplyOrder:   dto.ApplyOrder,
							LineStart:    ls,
							LineEnd:      le,
							Reason:       dto.Reason,
							PatchFormat:  dto.PatchFormat,
							UnifiedDiff:  dto.UnifiedDiff,
							RuleOpJSON:   datatypes.JSON(ruleOpBytes),
							Decision:     models.RemediationDecisionPending,
							VerifyStatus: models.RemediationVerifyUnverified,
						})
					}
					if cErr := tx.Create(&dbItems).Error; cErr != nil {
						return cErr
					}
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			result.CreatedCount++
			result.Plans = append(result.Plans, planRec)
		}
		if len(result.Plans) == before && len(gaps) == 0 {
			if hasRaw {
				result.SkippedCleanCount++
			} else {
				result.SkippedNoProtoCount++
			}
		}
	}

	return result, nil
}

type rawFileMeta struct {
	isUService       bool
	quarantineReason string
	category         string
}

// LoadRepoRawProtoFiles 优先从产品聚合目录树 raw/<subsystem>/<repo>/ 读取原始文件字节，
// 若磁盘不存在则回退读取 DB 最新 ProtoFileVersion.RawContentText。
func LoadRepoRawProtoFiles(
	ctx context.Context,
	db *gorm.DB,
	protosDir string,
	repo models.GitRepo,
	pfiles []models.ProtoFile,
) (map[string][]byte, map[string]rawFileMeta, error) {
	if len(pfiles) == 0 {
		if err := db.WithContext(ctx).
			Where("git_repo_id = ? AND is_deleted = false", repo.ID).
			Order("repo_file_path ASC, file_path ASC, id ASC").
			Find(&pfiles).Error; err != nil {
			return nil, nil, err
		}
	}

	verIDs := make([]uint64, 0, len(pfiles))
	for _, pf := range pfiles {
		if pf.LatestVersionID != nil && *pf.LatestVersionID > 0 {
			verIDs = append(verIDs, *pf.LatestVersionID)
		}
	}
	verByID := make(map[uint64]models.ProtoFileVersion, len(verIDs))
	if len(verIDs) > 0 {
		var vers []models.ProtoFileVersion
		if err := db.WithContext(ctx).Where("id IN ?", verIDs).Find(&vers).Error; err != nil {
			return nil, nil, err
		}
		for _, v := range vers {
			verByID[v.ID] = v
		}
	}

	subSlug := strings.TrimSpace(repo.SubsystemSlug)
	if subSlug == "" {
		subSlug = "_unassigned"
	}
	repoSlug := strings.TrimSpace(repo.Name)

	rawFiles := make(map[string][]byte, len(pfiles))
	metaMap := make(map[string]rawFileMeta, len(pfiles))

	for _, pf := range pfiles {
		relPath := strings.TrimSpace(pf.RepoFilePath)
		if relPath == "" {
			relPath = strings.TrimSpace(pf.FilePath)
		}
		if relPath == "" {
			continue
		}
		relPath = strings.TrimPrefix(filepath.ToSlash(relPath), "/")

		var rawBytes []byte
		if protosDir != "" && repoSlug != "" {
			diskCandidate := filepath.Join(protosDir, "raw", subSlug, repoSlug, filepath.FromSlash(relPath))
			if b, rErr := os.ReadFile(diskCandidate); rErr == nil {
				rawBytes = b
			}
		}
		if rawBytes == nil && pf.LatestVersionID != nil {
			if v, ok := verByID[*pf.LatestVersionID]; ok {
				if v.RawContentText != "" {
					rawBytes = []byte(v.RawContentText)
				} else if v.ContentText != "" {
					rawBytes = []byte(v.ContentText)
				}
			}
		}
		if rawBytes == nil {
			continue
		}

		qReason := ""
		if pf.PipelineStatus == models.ProtoPipelineQuarantined {
			qReason = strings.TrimSpace(pf.StatusReason)
			if qReason == "" {
				qReason = "文件在流水线中被隔离，需人工确认依赖或符号冲突"
			}
		}

		cat := strings.TrimSpace(pf.Category)
		if cat == "" {
			cat = "BUSINESS"
		}
		rawFiles[relPath] = rawBytes
		metaMap[relPath] = rawFileMeta{
			isUService:       pf.IsUServiceSource,
			quarantineReason: qReason,
			category:         cat,
		}
	}

	return rawFiles, metaMap, nil
}

// computePlanChecksum 对冻结快照中的关键字段计算 SHA-256 摘要，保证契约完整性。
func computePlanChecksum(plan RemediationPlanV1) string {
	clone := plan
	clone.ChecksumSHA256 = ""
	raw, _ := json.Marshal(clone)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
