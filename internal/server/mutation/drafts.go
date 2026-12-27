package mutation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// GenerateDraftsInput 批量生成边界草稿输入。
type GenerateDraftsInput struct {
	FieldPaths []string `json:"field_paths"`
	MaxDrafts  int      `json:"max_drafts"`
}

// GenerateDraftsResult 批量生成边界草稿结果。
type GenerateDraftsResult struct {
	Suite models.GoldenSuite
	Items []models.GoldenSuiteItemSummary
}

type boundaryDraftSpec struct {
	FieldPath string
	NewVal    interface{}
	Label     string
}

func cloneJSONObject(src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return map[string]interface{}{}
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return map[string]interface{}{}
	}
	var dst map[string]interface{}
	if err := json.Unmarshal(raw, &dst); err != nil || dst == nil {
		return map[string]interface{}{}
	}
	return dst
}

func setNestedJSONValue(root map[string]interface{}, fieldPath string, val interface{}) {
	parts := strings.Split(strings.TrimSpace(fieldPath), ".")
	if len(parts) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		p := parts[i]
		nextMap, ok := cur[p].(map[string]interface{})
		if !ok || nextMap == nil {
			nextMap = map[string]interface{}{}
			cur[p] = nextMap
		}
		cur = nextMap
	}
	cur[parts[len(parts)-1]] = val
}

func getNestedJSONValue(root map[string]interface{}, fieldPath string) interface{} {
	parts := strings.Split(strings.TrimSpace(fieldPath), ".")
	var cur interface{} = root
	for _, p := range parts {
		m, ok := cur.(map[string]interface{})
		if !ok || m == nil {
			return nil
		}
		cur = m[p]
	}
	return cur
}

func collectBoundarySpecs(
	fields []decoder.ProtoFieldNodeDTO,
	coveredEnums map[string]map[string]bool,
	filterSet map[string]bool,
) []boundaryDraftSpec {
	var specs []boundaryDraftSpec
	var walk func(list []decoder.ProtoFieldNodeDTO)
	walk = func(list []decoder.ProtoFieldNodeDTO) {
		for _, f := range list {
			fp := strings.TrimSpace(f.FieldPath)
			if fp == "" {
				fp = f.Name
			}
			if f.Kind == "MESSAGE" && f.Cardinality != "REPEATED" && len(f.Children) > 0 {
				walk(f.Children)
				continue
			}
			if len(filterSet) > 0 && !filterSet[fp] {
				continue
			}
			if f.IsMap {
				continue
			}
			if f.Cardinality == "REPEATED" {
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: []interface{}{}, Label: "empty-list"})
				continue
			}
			switch f.Kind {
			case "INT32", "SINT32", "SFIXED32":
				specs = append(specs,
					boundaryDraftSpec{FieldPath: fp, NewVal: 0, Label: "0"},
					boundaryDraftSpec{FieldPath: fp, NewVal: -1, Label: "-1"},
				)
			case "INT64", "SINT64", "SFIXED64":
				specs = append(specs,
					boundaryDraftSpec{FieldPath: fp, NewVal: "0", Label: "0"},
					boundaryDraftSpec{FieldPath: fp, NewVal: "-1", Label: "-1"},
				)
			case "UINT32", "FIXED32":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: 0, Label: "0"})
			case "UINT64", "FIXED64":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: "0", Label: "0"})
			case "FLOAT", "DOUBLE":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: 0, Label: "0"})
			case "STRING":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: "", Label: "empty"})
			case "ENUM":
				cov := coveredEnums[fp]
				for _, ev := range f.EnumValues {
					numKey := fmt.Sprintf("%d", ev.Number)
					if cov != nil && (cov[ev.Name] || cov[numKey]) {
						continue
					}
					specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: ev.Name, Label: ev.Name})
				}
			}
		}
	}
	walk(fields)
	return specs
}

// GenerateMutationDrafts 基于种子黄金用例与 Proto Schema 批量裂变边界/未覆盖枚举草稿。
func GenerateMutationDrafts(ctx context.Context, db *gorm.DB, reg *decoder.Registry, productID uint, suiteID, itemID uint64, actor Actor, req GenerateDraftsInput) (*GenerateDraftsResult, error) {
	maxDrafts := req.MaxDrafts
	if maxDrafts <= 0 {
		maxDrafts = 20
	}
	if maxDrafts > 50 {
		maxDrafts = 50
	}

	suite, findErr := findGoldenSuiteInProduct(db.WithContext(ctx), productID, suiteID)
	if findErr != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
	}

	var seedItem models.GoldenSuiteItem
	if err := db.WithContext(ctx).Where("suite_id = ? AND id = ?", suite.ID, itemID).First(&seedItem).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NewHTTPServiceError(http.StatusNotFound, "种子黄金用例不存在")
		}
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询种子用例失败: "+err.Error())
	}

	if seedItem.ItemStatus == models.GoldenItemStatusDraft && seedItem.CreatedBy != actor.UserID {
		return nil, NewHTTPServiceError(http.StatusForbidden, "只能使用本人草稿生成用例")
	}
	parsedSeed, pErr := crosrpc.ParsePacket(seedItem.RawReqPacket)
	if pErr != nil || parsedSeed == nil || parsedSeed.Req == nil {
		return nil, NewCodedHTTPServiceError(http.StatusUnprocessableEntity, diff.ErrCodeSeedFrameTruncated, "种子请求帧无法解析")
	}
	if parsedSeed.Req.ReqType == crosrpc.ReqTypeOneway {
		return nil, NewCodedHTTPServiceError(http.StatusUnprocessableEntity, diff.ErrCodeOnewayUnsupported, "单向接口不支持生成变异草稿")
	}

	if reg == nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "Schema 解码注册表未就绪")
	}
	tree, foundOp, tErr := reg.GetOperationSchemaTreeByMethodForProduct(productID, seedItem.ServiceName, seedItem.Operation)
	if tErr != nil || tree == nil || tree.ReqMessage == nil {
		return nil, NewCodedHTTPServiceError(http.StatusUnprocessableEntity, diff.ErrCodeSchemaNotFound, "未找到目标接口的请求 Schema 定义")
	}
	if foundOp != nil && (foundOp.ClientStreaming || foundOp.ServerStreaming) {
		return nil, NewCodedHTTPServiceError(http.StatusUnprocessableEntity, diff.ErrCodeStreamingUnsupported, "流式接口不支持生成变异草稿")
	}

	seedPayloadBytes := seedItem.RawReqPacket[parsedSeed.PayloadOffset:]
	decRes, _ := reg.DecodePayloadWithUnknownCheckForProduct(productID, seedItem.ServiceName, seedItem.Operation, crosrpc.MsgTypeReq, seedPayloadBytes)
	var seedMap map[string]interface{}
	if len(decRes.JSONBytes) > 0 {
		if uErr := json.Unmarshal(decRes.JSONBytes, &seedMap); uErr != nil {
			seedMap = map[string]interface{}{}
		}
	}
	if seedMap == nil {
		seedMap = map[string]interface{}{}
	}

	var sameOpItems []models.GoldenSuiteItem
	db.WithContext(ctx).
		Where("suite_id = ? AND service_name = ? AND operation = ? AND (item_status<>? OR created_by=?)", suite.ID, seedItem.ServiceName, seedItem.Operation, models.GoldenItemStatusDraft, actor.UserID).
		Find(&sameOpItems)
	coveredEnums := make(map[string]map[string]bool)
	for _, it := range sameOpItems {
		pIt, err := crosrpc.ParsePacket(it.RawReqPacket)
		if err != nil || pIt == nil || len(it.RawReqPacket) < pIt.PayloadOffset {
			continue
		}
		dIt, _ := reg.DecodePayloadWithUnknownCheckForProduct(productID, it.ServiceName, it.Operation, crosrpc.MsgTypeReq, it.RawReqPacket[pIt.PayloadOffset:])
		if len(dIt.JSONBytes) == 0 {
			continue
		}
		var mIt map[string]interface{}
		if json.Unmarshal(dIt.JSONBytes, &mIt) != nil || mIt == nil {
			continue
		}
		for _, f := range tree.ReqMessage.Fields {
			if f.Kind != "ENUM" {
				continue
			}
			fp := strings.TrimSpace(f.FieldPath)
			if fp == "" {
				fp = f.Name
			}
			if val := getNestedJSONValue(mIt, fp); val != nil {
				if coveredEnums[fp] == nil {
					coveredEnums[fp] = make(map[string]bool)
				}
				coveredEnums[fp][fmt.Sprintf("%v", val)] = true
			}
		}
	}

	filterSet := make(map[string]bool, len(req.FieldPaths))
	for _, p := range req.FieldPaths {
		if tp := strings.TrimSpace(p); tp != "" {
			filterSet[tp] = true
		}
	}

	var existingMocks []agentproto.MockRuleDownstream
	if len(seedItem.ScopedMocks) > 0 {
		if uErr := json.Unmarshal(seedItem.ScopedMocks, &existingMocks); uErr != nil {
			existingMocks = nil
		}
	}
	seedFP := diff.ComputeMutationReqFingerprint(seedPayloadBytes, existingMocks)
	seenFPs := map[string]bool{seedFP: true}

	specs := collectBoundarySpecs(tree.ReqMessage.Fields, coveredEnums, filterSet)

	type preparedDraft struct {
		Name      string
		ReqFrame  []byte
		PatchJSON datatypes.JSON
	}
	var toCreate []preparedDraft
	for _, spec := range specs {
		if len(toCreate) >= maxDrafts {
			break
		}
		candMap := cloneJSONObject(seedMap)
		oldVal := getNestedJSONValue(seedMap, spec.FieldPath)
		setNestedJSONValue(candMap, spec.FieldPath, spec.NewVal)
		candJSONBytes, mErr := json.Marshal(candMap)
		if mErr != nil {
			continue
		}
		pbPayload, _, eErr := reg.EncodeJSONToProtoPayloadForProduct(productID, seedItem.ServiceName, seedItem.Operation, crosrpc.MsgTypeReq, candJSONBytes)
		if eErr != nil {
			continue
		}
		fp := diff.ComputeMutationReqFingerprint(pbPayload, existingMocks)
		if seenFPs[fp] {
			continue
		}
		seenFPs[fp] = true

		rebuiltFrame, fErr := crosrpc.RebuildReqFrame(seedItem.RawReqPacket, pbPayload, 0, true)
		if fErr != nil {
			continue
		}
		patches := []models.MutationPatch{{
			TargetScope: "REQ",
			FieldPath:   spec.FieldPath,
			Action:      "SET",
			OldValue:    oldVal,
			NewValue:    spec.NewVal,
		}}
		patchRaw, _ := json.Marshal(patches)
		toCreate = append(toCreate, preparedDraft{
			Name:      fmt.Sprintf("%s [边界:%s=%s]", seedItem.Name, spec.FieldPath, spec.Label),
			ReqFrame:  rebuiltFrame,
			PatchJSON: datatypes.JSON(patchRaw),
		})
	}

	if len(toCreate) == 0 {
		return &GenerateDraftsResult{
			Suite: *suite,
			Items: []models.GoldenSuiteItemSummary{},
		}, nil
	}

	var createdItems []models.GoldenSuiteItem
	if txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		nextOrder, ordErr := AllocateNextOrderNoLocked(tx, suite.ID)
		if ordErr != nil {
			return ordErr
		}
		for i, pd := range toCreate {
			parentID := seedItem.ID
			rec := models.GoldenSuiteItem{
				SuiteID:                 suite.ID,
				OrderNo:                 nextOrder + i,
				Name:                    pd.Name,
				OriginType:              models.GoldenItemOriginMutated,
				ItemStatus:              models.GoldenItemStatusDraft,
				CreatedBy:               actor.UserID,
				EventInjectionSnapshots: seedItem.EventInjectionSnapshots,
				CSGSnapshots:            seedItem.CSGSnapshots,
				ParentItemID:            &parentID,
				MutationPatchJSON:       pd.PatchJSON,
				VerificationMode:        models.VerificationModeBaselineDiff,
				StrictMockMatch:         seedItem.StrictMockMatch,
				SourceSessionID:         seedItem.SourceSessionID,
				SourceRecordID:          seedItem.SourceRecordID,
				ServiceName:             seedItem.ServiceName,
				Operation:               seedItem.Operation,
				RawReqPacket:            pd.ReqFrame,
				RawRspPacket:            []byte{},
				BaselineStatus:          0,
				RspSegCount:             1,
				ScopedMocks:             seedItem.ScopedMocks,
				EgressEndpoints:         seedItem.EgressEndpoints,
				MaskRulesJSON:           seedItem.MaskRulesJSON,
			}
			if cErr := tx.Create(&rec).Error; cErr != nil {
				return cErr
			}
			createdItems = append(createdItems, rec)
		}
		return nil
	}); txErr != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "持久化边界草稿用例失败: "+txErr.Error())
	}

	summaries := make([]models.GoldenSuiteItemSummary, 0, len(createdItems))
	for _, it := range createdItems {
		summaries = append(summaries, it.ToSummary())
	}
	return &GenerateDraftsResult{
		Suite: *suite,
		Items: summaries,
	}, nil
}
