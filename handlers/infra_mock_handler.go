package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/crosrpc"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type infraMockFixtureReq struct {
	ServiceName    string          `json:"service_name"`
	Operation      string          `json:"operation"`
	StatusCode     uint64          `json:"status_code"`
	RspPayloadJSON json.RawMessage `json:"rsp_payload_json"`
	SourceRecordID *uint64         `json:"source_record_id"`
	Enabled        *bool           `json:"enabled"`
	Description    string          `json:"description"`
}

func operatorNameFromCtx(c *gin.Context) string {
	uc := commonAuth.GetUserContext(c)
	if uc != nil && strings.TrimSpace(uc.Name) != "" {
		return strings.TrimSpace(uc.Name)
	}
	if uc != nil && strings.TrimSpace(uc.Username) != "" {
		return strings.TrimSpace(uc.Username)
	}
	return "admin"
}

func buildInfraMockPackets(
	productID uint,
	svcName, opName string,
	statusCode uint64,
	rawJSON json.RawMessage,
	reg *decoder.Registry,
) (normJSON []byte, reqPkt []byte, rspPkt []byte, err error) {
	trimmedJSON := strings.TrimSpace(string(rawJSON))
	if trimmedJSON == "" {
		trimmedJSON = "{}"
	}
	if !json.Valid([]byte(trimmedJSON)) {
		return nil, nil, nil, errors.New("rsp_payload_json 必须是合法 JSON")
	}

	var rspPayload []byte
	isEmptyObj := trimmedJSON == "{}" || trimmedJSON == "null"
	var opSchema *decoder.CompiledOperation
	if reg != nil {
		opSchema = reg.LookupOperationForProduct(productID, svcName, opName)
	}

	if opSchema != nil {
		encoded, fieldErrs, encErr := reg.EncodeJSONToProtoPayloadForProduct(productID, svcName, opName, crosrpc.MsgTypeRsp, []byte(trimmedJSON))
		if len(fieldErrs) > 0 {
			return nil, nil, nil, fmt.Errorf("响应 JSON 校验失败: %s", fieldErrs[0].Message)
		}
		if encErr != nil {
			return nil, nil, nil, fmt.Errorf("编码响应 Protobuf 载荷失败: %w", encErr)
		}
		rspPayload = encoded
	} else if !isEmptyObj {
		return nil, nil, nil, fmt.Errorf("未找到 %s:%s 的激活 Proto 描述集，仅支持空 JSON ({}) 合成空载荷应答或从已有录制记录导入", svcName, opName)
	}

	reqPkt, rspPkt, err = crosrpc.BuildSynthesizedMockPairFrames(svcName, opName, nil, rspPayload, statusCode)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("构建 CROS RPC 兜底帧失败: %w", err)
	}
	return []byte(trimmedJSON), reqPkt, rspPkt, nil
}

// ListInfraMockFixtures 查询本产品级基础设施公共兜底 Mock 夹具清单 (GET /api/infra-mocks)
func ListInfraMockFixtures(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	productID := GetProductID(c)
	var items []models.InfraMockFixture
	if err := models.DB.WithContext(c.Request.Context()).
		Where("product_id = ?", productID).
		Order("id DESC").
		Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if items == nil {
		items = []models.InfraMockFixture{}
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
}

// CreateInfraMockFixture 创建产品级基础设施公共兜底 Mock 夹具 (POST /api/infra-mocks, AdminOnly)
func CreateInfraMockFixture(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	var req infraMockFixtureReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求载荷格式错误: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	operator := operatorNameFromCtx(c)
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	var (
		svcName    string
		opName     string
		statusCode uint64
		normJSON   []byte
		reqPkt     []byte
		rspPkt     []byte
	)

	if req.SourceRecordID != nil && *req.SourceRecordID > 0 {
		var rec models.RpcRecord
		if err := models.DB.WithContext(c.Request.Context()).
			Where("id = ? AND product_id = ?", *req.SourceRecordID, productID).
			First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "源 RPC 记录不存在或不属于当前产品"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if rec.IsTruncated || len(rec.RawReqPacket) == 0 || len(rec.RawRspPacket) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "源 RPC 记录缺少完整成对二进制请求/应答帧"})
			return
		}
		svcName = strings.TrimSpace(rec.ServiceName)
		opName = strings.TrimSpace(rec.Operation)
		statusCode = uint64(rec.StatusCode)
		reqPkt = append([]byte(nil), rec.RawReqPacket...)
		rspPkt = append([]byte(nil), rec.RawRspPacket...)
		normJSON = []byte("{}")
		if len(rec.PayloadJSON) > 0 && json.Valid(rec.PayloadJSON) {
			normJSON = rec.PayloadJSON
		}
	} else {
		svcName = strings.TrimSpace(req.ServiceName)
		opName = strings.TrimSpace(req.Operation)
		if svcName == "" || opName == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "service_name 与 operation 不能为空"})
			return
		}
		statusCode = req.StatusCode
		reg, _ := depsFromContext(c).DecoderRegistry()
		var bErr error
		normJSON, reqPkt, rspPkt, bErr = buildInfraMockPackets(productID, svcName, opName, statusCode, req.RspPayloadJSON, reg)
		if bErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": bErr.Error()})
			return
		}
	}

	var existing models.InfraMockFixture
	if err := models.DB.WithContext(c.Request.Context()).
		Where("product_id = ? AND service_name = ? AND operation = ?", productID, svcName, opName).
		First(&existing).Error; err == nil {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("该产品下已存在 %s:%s 的基础设施兜底夹具", svcName, opName)})
		return
	}

	fixture := models.InfraMockFixture{
		ProductID:      productID,
		ServiceName:    svcName,
		Operation:      opName,
		StatusCode:     models.U64Numeric(statusCode),
		RspPayloadJSON: datatypes.JSON(normJSON),
		RawReqPacket:   reqPkt,
		RawRspPacket:   rspPkt,
		SourceRecordID: req.SourceRecordID,
		Enabled:        enabled,
		Description:    strings.TrimSpace(req.Description),
		CreatedBy:      operator,
		UpdatedBy:      operator,
	}
	if err := models.DB.WithContext(c.Request.Context()).Create(&fixture).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建基础设施兜底夹具失败: " + err.Error()})
		return
	}

	recordAudit(
		c,
		"create_infra_mock",
		commonModels.AuditLevelP1,
		fmt.Sprintf("新增基础设施兜底 Mock: %s:%s", fixture.ServiceName, fixture.Operation),
		"infra_mock_fixture",
		fixture.ID,
		fixture.ServiceName+":"+fixture.Operation,
		nil,
		fixture,
	)

	c.JSON(http.StatusCreated, fixture)
}

// UpdateInfraMockFixture 更新产品级基础设施公共兜底 Mock 夹具 (PUT /api/infra-mocks/:id, AdminOnly)
func UpdateInfraMockFixture(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的夹具 ID"})
		return
	}
	var req struct {
		StatusCode     *uint64         `json:"status_code"`
		RspPayloadJSON json.RawMessage `json:"rsp_payload_json"`
		Enabled        *bool           `json:"enabled"`
		Description    *string         `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求载荷格式错误: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var fixture models.InfraMockFixture
	if err := models.DB.WithContext(c.Request.Context()).
		Where("id = ? AND product_id = ?", id, productID).
		First(&fixture).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "基础设施兜底夹具不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	before := fixture

	if req.Enabled != nil {
		fixture.Enabled = *req.Enabled
	}
	if req.Description != nil {
		fixture.Description = strings.TrimSpace(*req.Description)
	}
	needRebuild := false
	nextStatus := uint64(fixture.StatusCode)
	if req.StatusCode != nil {
		nextStatus = *req.StatusCode
		needRebuild = true
	}
	nextPayload := json.RawMessage(fixture.RspPayloadJSON)
	if len(req.RspPayloadJSON) > 0 {
		nextPayload = req.RspPayloadJSON
		needRebuild = true
	}

	if needRebuild {
		reg, _ := depsFromContext(c).DecoderRegistry()
		normJSON, reqPkt, rspPkt, bErr := buildInfraMockPackets(productID, fixture.ServiceName, fixture.Operation, nextStatus, nextPayload, reg)
		if bErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": bErr.Error()})
			return
		}
		fixture.StatusCode = models.U64Numeric(nextStatus)
		fixture.RspPayloadJSON = datatypes.JSON(normJSON)
		if len(fixture.RawReqPacket) == 0 {
			fixture.RawReqPacket = reqPkt
		}
		fixture.RawRspPacket = rspPkt
	}
	fixture.UpdatedBy = operatorNameFromCtx(c)

	if err := models.DB.WithContext(c.Request.Context()).Save(&fixture).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新基础设施兜底夹具失败: " + err.Error()})
		return
	}

	recordAudit(
		c,
		"update_infra_mock",
		commonModels.AuditLevelP1,
		fmt.Sprintf("更新基础设施兜底 Mock: %s:%s", fixture.ServiceName, fixture.Operation),
		"infra_mock_fixture",
		fixture.ID,
		fixture.ServiceName+":"+fixture.Operation,
		before,
		fixture,
	)

	c.JSON(http.StatusOK, fixture)
}

// DeleteInfraMockFixture 删除产品级基础设施公共兜底 Mock 夹具 (DELETE /api/infra-mocks/:id, AdminOnly)
func DeleteInfraMockFixture(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的夹具 ID"})
		return
	}

	productID := GetProductID(c)
	var fixture models.InfraMockFixture
	if err := models.DB.WithContext(c.Request.Context()).
		Where("id = ? AND product_id = ?", id, productID).
		First(&fixture).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "基础设施兜底夹具不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if err := models.DB.WithContext(c.Request.Context()).Delete(&fixture).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除基础设施兜底夹具失败: " + err.Error()})
		return
	}

	recordAudit(
		c,
		"delete_infra_mock",
		commonModels.AuditLevelP1,
		fmt.Sprintf("删除基础设施兜底 Mock: %s:%s", fixture.ServiceName, fixture.Operation),
		"infra_mock_fixture",
		fixture.ID,
		fixture.ServiceName+":"+fixture.Operation,
		fixture,
		nil,
	)

	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
