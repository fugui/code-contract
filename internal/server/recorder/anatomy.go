package recorder

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/crosrpc"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ByteSliceSegment 字节切片段
type ByteSliceSegment struct {
	OffsetStart  int    `json:"offsetStart"`
	ByteLength   int    `json:"byteLength"`
	FieldName    string `json:"fieldName"`
	RawHex       string `json:"rawHex"`
	DisplayValue string `json:"displayValue"`
}

// CommHeadAnatomyDTO ① 第一段：24B 公共头偏移位图
type CommHeadAnatomyDTO struct {
	MagicAscii        string             `json:"magicAscii"`
	TransportProtocol int                `json:"transportProtocol"`
	TransportName     string             `json:"transportName"`
	SNODec            string             `json:"snoDec"`
	SNOHex            string             `json:"snoHex"`
	UILength          int                `json:"uiLength"`
	USHeadLen         int                `json:"usHeadLen"`
	UCMsgType         int                `json:"ucMsgType"`
	MsgTypeName       string             `json:"msgTypeName"`
	IsPacked          int                `json:"isPacked"`
	Segments          []ByteSliceSegment `json:"segments"`
}

// SessionHeadFieldDTO 会话头字段行
type SessionHeadFieldDTO struct {
	Name        string `json:"name"`
	OffsetRange string `json:"offsetRange"`
	Value       string `json:"value"`
}

// TimingBreakdownUsDTO 会话耗时拆解
type TimingBreakdownUsDTO struct {
	ClientToServerUs    *int64 `json:"clientToServerUs,omitempty"`
	ServerProcessUs     *int64 `json:"serverProcessUs,omitempty"`
	NetworkAndFramingUs *int64 `json:"networkAndFramingUs,omitempty"`
	QueueWaitUs         *int64 `json:"queueWaitUs,omitempty"`
	ServerExecUs        *int64 `json:"serverExecUs,omitempty"`
}

// MngHeadSummaryDTO 管理会话头语义摘要 (RPC_MNG_HEAD_S)
type MngHeadSummaryDTO struct {
	Role         uint16 `json:"role"`
	RoleName     string `json:"roleName"`
	Type         uint16 `json:"type"`
	TypeName     string `json:"typeName"`
	RspResult    bool   `json:"rspResult"`
	ProcName     string `json:"procName"`
	ProcRet      uint32 `json:"procRet"`
	SvrAuthorize bool   `json:"svrAuthorize"`
	EnCryption   uint8  `json:"encryption"`
	EnIntegrity  uint8  `json:"enIntegrity"`
	CipherSuite  uint8  `json:"cipherSuite"`
}

// SessionHeadAnatomyDTO ② 第二段：会话头明细与耗时
type SessionHeadAnatomyDTO struct {
	HeadKind          string                `json:"headKind"` // "REQ" | "RSP" | "MNG"
	DetectedVersion   string                `json:"detectedVersion"`
	SessionHeadLen    int                   `json:"sessionHeadLen"`
	ServiceName       string                `json:"serviceName"`
	Operation         string                `json:"operation"`
	ReqType           *int                  `json:"reqType,omitempty"`
	UIStatusCode      *uint32               `json:"uiStatusCode,omitempty"`
	ULLStatusCode     *string               `json:"ullStatusCode,omitempty"`
	RspMsgNo          *int                  `json:"rspMsgNo,omitempty"`
	TraceBuffHex      string                `json:"traceBuffHex,omitempty"`
	TimingBreakdownUs *TimingBreakdownUsDTO `json:"timingBreakdownUs,omitempty"`
	Mng               *MngHeadSummaryDTO    `json:"mng,omitempty"`
	Fields            []SessionHeadFieldDTO `json:"fields"`
}

// ExtendHeadTraceDTO DOTR Trace
type ExtendHeadTraceDTO struct {
	TraceIDHex      string `json:"traceIdHex"`
	SpanIDHex       string `json:"spanIdHex"`
	FatherSpanIDHex string `json:"fatherSpanIdHex"`
	RecordMsgSwitch int    `json:"recordMsgSwitch"`
}

// ExtendHeadItemDTO 扩展头项
type ExtendHeadItemDTO struct {
	UCType    int    `json:"ucType"`
	TypeName  string `json:"typeName"`
	USHeadLen int    `json:"usHeadLen"`
	RawHex    string `json:"rawHex"`
}

// ExtendHeadAnatomyDTO ③ 第三段：扩展头集合
type ExtendHeadAnatomyDTO struct {
	TotalExtendBytes  int                 `json:"totalExtendBytes"`
	Trace             *ExtendHeadTraceDTO `json:"trace,omitempty"`
	ServerEnqueueTime string              `json:"serverEnqueueTime,omitempty"`
	QueueWaitUs       *int64              `json:"queueWaitUs,omitempty"`
	Items             []ExtendHeadItemDTO `json:"items"`
}

// HexLineDTO 16B 对齐对照行
type HexLineDTO struct {
	OffsetHex string `json:"offsetHex"`
	HexCols   string `json:"hexCols"`
	ASCIICols string `json:"asciiCols"`
	Region    string `json:"region"` // 'COMM_HEAD' | 'SESSION_HEAD' | 'EXTEND_HEAD' | 'PAYLOAD'
}

// PayloadAnatomyDTO ④ 第四段：载荷 JSON 与 Hex
type PayloadAnatomyDTO struct {
	PayloadOffset    int          `json:"payloadOffset"`
	PayloadLength    int          `json:"payloadLength"`
	IsTruncated      bool         `json:"isTruncated"`
	IsReplayable     bool         `json:"isReplayable"`
	DecodeStatus     string       `json:"decodeStatus"`
	SchemaName       string       `json:"schemaName,omitempty"`
	SchemaVersion    *int         `json:"schemaVersion,omitempty"`
	MessageFullName  string       `json:"messageFullName,omitempty"`
	DecodedJSON      interface{}  `json:"decodedJson,omitempty"`
	RawFrameHexLines []HexLineDTO `json:"rawFrameHexLines"`
}

// FrameSideAnatomyDTO 单侧报文四段完整解剖
type FrameSideAnatomyDTO struct {
	CommHead     CommHeadAnatomyDTO    `json:"commHead"`
	SessionHead  SessionHeadAnatomyDTO `json:"sessionHead"`
	ExtendHead   ExtendHeadAnatomyDTO  `json:"extendHead"`
	Payload      PayloadAnatomyDTO     `json:"payload"`
	SegmentCount int                   `json:"segmentCount"`
}

// PacketAnatomyDrawerDTO 四段式报文解剖完整 DTO
type PacketAnatomyDrawerDTO struct {
	RecordID           string               `json:"recordId"`
	SessionID          string               `json:"sessionId"`
	Direction          string               `json:"direction"`
	ExchangeType       string               `json:"exchangeType"`
	RoundTripLatencyUs *int64               `json:"roundTripLatencyUs,omitempty"`
	SrcModuleName      string               `json:"srcModuleName,omitempty"`
	DstModuleName      string               `json:"dstModuleName,omitempty"`
	ReqSide            *FrameSideAnatomyDTO `json:"reqSide,omitempty"`
	RspSide            *FrameSideAnatomyDTO `json:"rspSide,omitempty"`
}

// BuildPacketAnatomy 组装单条 RpcRecord 的请求侧与应答侧四段解剖 DTO
func BuildPacketAnatomy(record *models.RpcRecord, dec *decoder.Registry) (*PacketAnatomyDrawerDTO, error) {
	if record == nil {
		return nil, fmt.Errorf("record cannot be nil")
	}

	dto := &PacketAnatomyDrawerDTO{
		RecordID:           fmt.Sprintf("%d", record.ID),
		SessionID:          fmt.Sprintf("%d", record.SessionID),
		Direction:          record.Direction,
		ExchangeType:       record.ExchangeType,
		RoundTripLatencyUs: record.LatencyUs,
	}

	if record.SrcModuleID != nil {
		dto.SrcModuleName = fmt.Sprintf("MOD_%d", *record.SrcModuleID)
	}
	if record.DstModuleID != nil {
		dto.DstModuleName = fmt.Sprintf("MOD_%d", *record.DstModuleID)
	}

	// 1. 请求侧解剖 (非 RSP_ORPHAN 时存在)
	if len(record.RawReqPacket) > 0 {
		reqSide, err := buildSingleFrameSide(record.ProductID, record.RawReqPacket, record.IsTruncated, record.IsReplayable, false, 1, dec, nil)
		if err == nil {
			dto.ReqSide = reqSide
		}
	}

	// 2. 应答侧解剖 (非 ONEWAY 与 REQ_ONLY 时存在)
	if len(record.RawRspPacket) > 0 {
		segCount := record.RspSegCount
		if segCount <= 0 {
			segCount = 1
		}
		rspSide, err := buildSingleFrameSide(record.ProductID, record.RawRspPacket, record.IsTruncated, record.IsReplayable, true, segCount, dec, record.LatencyUs)
		if err == nil {
			dto.RspSide = rspSide
		}
	}

	return dto, nil
}

// BuildSingleFrameSide 组装单侧报文（请求侧或应答侧）四段式完整解剖
func BuildSingleFrameSide(
	raw []byte,
	isTruncated bool,
	isReplayable bool,
	isRsp bool,
	segCount int,
	dec *decoder.Registry,
) (*FrameSideAnatomyDTO, error) {
	return buildSingleFrameSide(0, raw, isTruncated, isReplayable, isRsp, segCount, dec, nil)
}

// BuildSingleFrameSideForProduct 按产品隔离的 Proto 注册池组装单侧报文四段式完整解剖。
func BuildSingleFrameSideForProduct(
	productID uint,
	raw []byte,
	isTruncated bool,
	isReplayable bool,
	isRsp bool,
	segCount int,
	dec *decoder.Registry,
) (*FrameSideAnatomyDTO, error) {
	return buildSingleFrameSide(productID, raw, isTruncated, isReplayable, isRsp, segCount, dec, nil)
}

func buildSingleFrameSide(
	productID uint,
	raw []byte,
	isTruncated bool,
	isReplayable bool,
	isRsp bool,
	segCount int,
	dec *decoder.Registry,
	roundTripLatencyUs *int64,
) (*FrameSideAnatomyDTO, error) {
	parsed, err := crosrpc.ParsePacket(raw)
	if err != nil && len(raw) < 24 {
		return nil, err
	}

	var comm crosrpc.CommHead
	if parsed != nil {
		comm = parsed.Comm
	} else {
		comm, _ = crosrpc.ParseCommHead(raw)
	}

	// 1. CommHead (24B) 6 色块切片
	commHeadDTO := CommHeadAnatomyDTO{
		MagicAscii:        "CSE.TCP",
		TransportProtocol: int(comm.TransportProto),
		TransportName:     crosrpc.TransportProtoName(comm.TransportProto),
		SNODec:            fmt.Sprintf("%d", comm.SNO),
		SNOHex:            fmt.Sprintf("0x%016x", comm.SNO),
		UILength:          int(comm.Length),
		USHeadLen:         int(comm.HeadLen),
		UCMsgType:         int(comm.MsgType),
		IsPacked:          int(comm.IsPacked),
		Segments:          []ByteSliceSegment{},
	}
	commHeadDTO.MsgTypeName = crosrpc.MsgTypeName(comm.MsgType)

	if len(raw) >= 24 {
		commHeadDTO.Segments = []ByteSliceSegment{
			{OffsetStart: 0, ByteLength: 8, FieldName: "unMagicInfo", RawHex: formatHex(raw[0:8]), DisplayValue: fmt.Sprintf("\"CSE.TCP\" + %s", crosrpc.TransportProtoShortLabel(comm.TransportProto))},
			{OffsetStart: 8, ByteLength: 8, FieldName: "ullSNO", RawHex: formatHex(raw[8:16]), DisplayValue: fmt.Sprintf("0x%016x", comm.SNO)},
			{OffsetStart: 16, ByteLength: 4, FieldName: "uiLength", RawHex: formatHex(raw[16:20]), DisplayValue: fmt.Sprintf("%d", comm.Length)},
			{OffsetStart: 20, ByteLength: 2, FieldName: "usHeadLen", RawHex: formatHex(raw[20:22]), DisplayValue: fmt.Sprintf("%d", comm.HeadLen)},
			{OffsetStart: 22, ByteLength: 1, FieldName: "ucMsgType", RawHex: formatHex(raw[22:23]), DisplayValue: fmt.Sprintf("%d (%s)", comm.MsgType, commHeadDTO.MsgTypeName)},
			{OffsetStart: 23, ByteLength: 1, FieldName: "isPacked", RawHex: formatHex(raw[23:24]), DisplayValue: fmt.Sprintf("%d", comm.IsPacked)},
		}
	}

	var mngHead *crosrpc.MngHead
	if parsed != nil && parsed.Mng != nil {
		mngHead = parsed.Mng
	} else if crosrpc.IsMngMsgType(comm.MsgType) && len(raw) >= crosrpc.CommHeadLen+crosrpc.MngHeadMinLen &&
		(comm.MsgType == crosrpc.MsgTypeMng || comm.MsgType == crosrpc.MsgTypeMngReq || comm.MsgType == crosrpc.MsgTypeUUIDReq) {
		if mh, mErr := crosrpc.ParseMngHead(raw[crosrpc.CommHeadLen:]); mErr == nil {
			mngHead = mh
		}
	}

	// 2. SessionHead
	sessDTO := SessionHeadAnatomyDTO{
		HeadKind:       "REQ",
		SessionHeadLen: int(comm.HeadLen),
		Fields:         []SessionHeadFieldDTO{},
	}
	if isRsp {
		sessDTO.HeadKind = "RSP"
	}
	if parsed != nil && parsed.Req != nil {
		sessDTO.DetectedVersion = fmt.Sprintf("V%02d (%dB)", parsed.Req.MsgStructVer, comm.HeadLen)
		sessDTO.ServiceName = parsed.Req.ServiceName
		sessDTO.Operation = parsed.Req.Operation
		reqT := int(parsed.Req.ReqType)
		sessDTO.ReqType = &reqT
		sessDTO.Fields = []SessionHeadFieldDTO{
			{Name: "usVersion", OffsetRange: "24..25", Value: fmt.Sprintf("%d", parsed.Req.MsgStructVer)},
			{Name: "usHeadLen", OffsetRange: "26..27", Value: fmt.Sprintf("%d", parsed.Req.ReqHeadLen)},
			{Name: "ascServiceName", OffsetRange: "32..95", Value: parsed.Req.ServiceName},
			{Name: "ascOperation", OffsetRange: "96..159", Value: parsed.Req.Operation},
			{Name: "ucReqType", OffsetRange: "160..160", Value: fmt.Sprintf("%d", parsed.Req.ReqType)},
		}
	} else if parsed != nil && parsed.Rsp != nil {
		sessDTO.DetectedVersion = fmt.Sprintf("V%02d (%dB)", parsed.Rsp.MsgStructVer, comm.HeadLen)
		sessDTO.ServiceName = parsed.Rsp.ServiceName
		sessDTO.Operation = parsed.Rsp.Operation
		code := uint32(parsed.Rsp.StatusCode)
		sessDTO.UIStatusCode = &code
		ullCodeStr := fmt.Sprintf("%d", parsed.Rsp.StatusCode)
		sessDTO.ULLStatusCode = &ullCodeStr
		msgNo := int(parsed.Rsp.RspMsgNo)
		sessDTO.RspMsgNo = &msgNo
		sessDTO.TraceBuffHex = hex.EncodeToString(parsed.Rsp.TraceBuff[:])

		sessDTO.TimingBreakdownUs = computeTimingBreakdown(parsed.Rsp, parsed.ServerEnqueue, roundTripLatencyUs)

		sessDTO.Fields = []SessionHeadFieldDTO{
			{Name: "usVersion", OffsetRange: "24..25", Value: fmt.Sprintf("%d", parsed.Rsp.MsgStructVer)},
			{Name: "usHeadLen", OffsetRange: "26..27", Value: fmt.Sprintf("%d", parsed.Rsp.RspHeadLen)},
			{Name: "uiStatusCode", OffsetRange: "28..31", Value: fmt.Sprintf("%d", parsed.Rsp.StatusCode)},
			{Name: "ascServiceName", OffsetRange: "48..111", Value: parsed.Rsp.ServiceName},
			{Name: "ascOperation", OffsetRange: "112..175", Value: parsed.Rsp.Operation},
			{Name: "usRspMsgNo", OffsetRange: "176..177", Value: fmt.Sprintf("%d", parsed.Rsp.RspMsgNo)},
		}
		if parsed.Rsp.ClientSendTime != nil && *parsed.Rsp.ClientSendTime > 0 {
			sessDTO.Fields = append(sessDTO.Fields, SessionHeadFieldDTO{
				Name: "ullClientSendTime", OffsetRange: "32..39", Value: fmt.Sprintf("%d", *parsed.Rsp.ClientSendTime),
			})
		}
		if parsed.Rsp.ServerRecvTime > 0 {
			sessDTO.Fields = append(sessDTO.Fields, SessionHeadFieldDTO{
				Name: "ullServerRecvTime", OffsetRange: "40..47", Value: fmt.Sprintf("%d", parsed.Rsp.ServerRecvTime),
			})
		}
		if parsed.Rsp.ServerSendTime > 0 {
			sessDTO.Fields = append(sessDTO.Fields, SessionHeadFieldDTO{
				Name: "ullServerSendTime", OffsetRange: "48..55", Value: fmt.Sprintf("%d", parsed.Rsp.ServerSendTime),
			})
		}
	} else if mngHead != nil {
		roleName := crosrpc.MngRoleName(mngHead.Role)
		typeName := crosrpc.MngTypeName(mngHead.Type)
		sessDTO.HeadKind = "MNG"
		sessDTO.DetectedVersion = fmt.Sprintf("RPC_MNG_HEAD_S (%dB)", crosrpc.MngHeadMinLen)
		sessDTO.Mng = &MngHeadSummaryDTO{
			Role:         mngHead.Role,
			RoleName:     roleName,
			Type:         mngHead.Type,
			TypeName:     typeName,
			RspResult:    mngHead.RspResult,
			ProcName:     mngHead.ProcName,
			ProcRet:      mngHead.ProcRet,
			SvrAuthorize: mngHead.SvrAuthorize,
			EnCryption:   mngHead.EnCryption,
			EnIntegrity:  mngHead.EnIntegrity,
			CipherSuite:  mngHead.CipherSuite,
		}
		sessDTO.Fields = []SessionHeadFieldDTO{
			{Name: "usRole", OffsetRange: "24..25", Value: fmt.Sprintf("%d (%s)", mngHead.Role, roleName)},
			{Name: "usType", OffsetRange: "26..27", Value: fmt.Sprintf("%d (%s)", mngHead.Type, typeName)},
			{Name: "bRspResult", OffsetRange: "28..31", Value: fmt.Sprintf("%t", mngHead.RspResult)},
			{Name: "acProcName", OffsetRange: "32..95", Value: mngHead.ProcName},
			{Name: "uiProcRet", OffsetRange: "96..99", Value: fmt.Sprintf("%d", mngHead.ProcRet)},
			{Name: "bSvrAuthorize", OffsetRange: "100..103", Value: fmt.Sprintf("%t", mngHead.SvrAuthorize)},
			{Name: "ucEnCryption", OffsetRange: "104..104", Value: fmt.Sprintf("%d", mngHead.EnCryption)},
			{Name: "ucEnIntegrity", OffsetRange: "105..105", Value: fmt.Sprintf("%d", mngHead.EnIntegrity)},
			{Name: "ucCipherSuite", OffsetRange: "106..106", Value: fmt.Sprintf("%d", mngHead.CipherSuite)},
		}
	} else if crosrpc.IsMngMsgType(comm.MsgType) {
		sessDTO.HeadKind = "MNG"
		sessDTO.DetectedVersion = fmt.Sprintf("%s (%dB)", crosrpc.MsgTypeName(comm.MsgType), comm.HeadLen)
	}

	// 3. ExtendHead
	extendDTO := ExtendHeadAnatomyDTO{
		Items: []ExtendHeadItemDTO{},
	}
	if parsed != nil {
		for _, ext := range parsed.ExtendHeads {
			extendDTO.TotalExtendBytes += int(ext.Len)
			tName := "UNKNOWN"
			if ext.Type == crosrpc.ExtTypeTraceKey {
				tName = "RPC_EXTEND_HEAD_TYPE_TRACE_KEY"
			} else if ext.Type == crosrpc.ExtTypeTimeStamp {
				tName = "RPC_EXTEND_HEAD_TYPE_TIME_STAMP"
			}
			extendDTO.Items = append(extendDTO.Items, ExtendHeadItemDTO{
				UCType:    int(ext.Type),
				TypeName:  tName,
				USHeadLen: int(ext.Len),
				RawHex:    hex.EncodeToString(ext.Raw),
			})
		}
		if parsed.Trace != nil {
			extendDTO.Trace = &ExtendHeadTraceDTO{
				TraceIDHex:      fmt.Sprintf("%016x", parsed.Trace.TraceID),
				SpanIDHex:       fmt.Sprintf("%016x", parsed.Trace.SpanID),
				FatherSpanIDHex: fmt.Sprintf("%016x", parsed.Trace.FatherSpanID),
				RecordMsgSwitch: int(parsed.Trace.RecordSwitch),
			}
		}
		if parsed.ServerEnqueue != nil {
			extendDTO.ServerEnqueueTime = fmt.Sprintf("%d", *parsed.ServerEnqueue)
		}
	}

	// 4. Payload & 16B aligned Hex lines
	payloadOffset := 24 + int(comm.HeadLen)
	if payloadOffset > len(raw) {
		payloadOffset = len(raw)
	}
	payloadBytes := raw[payloadOffset:]

	payloadDTO := PayloadAnatomyDTO{
		PayloadOffset: payloadOffset,
		PayloadLength: len(payloadBytes),
		IsTruncated:   isTruncated,
		IsReplayable:  isReplayable,
		DecodeStatus:  decoder.DecodeStatusNoSchemaRawHex,
	}

	if isTruncated {
		payloadDTO.DecodeStatus = decoder.DecodeStatusTruncated
	} else if mngHead != nil || crosrpc.IsMngMsgType(comm.MsgType) {
		payloadDTO.DecodeStatus = decoder.DecodeStatusMngRaw
	} else if dec != nil && sessDTO.ServiceName != "" {
		decRes := dec.DecodePayloadToJSONForProduct(productID, sessDTO.ServiceName, sessDTO.Operation, comm.MsgType, payloadBytes)
		payloadDTO.DecodeStatus = decRes.DecodeStatus
		payloadDTO.SchemaName = decRes.SchemaName
		payloadDTO.SchemaVersion = decRes.SchemaVersion
		payloadDTO.MessageFullName = decRes.MessageFullName
		if len(decRes.JSONBytes) > 0 {
			var obj interface{}
			if jsonErr := json.Unmarshal(decRes.JSONBytes, &obj); jsonErr == nil {
				payloadDTO.DecodedJSON = obj
			}
		}
	}

	hexLines := build16BAlignedHexLines(raw, int(comm.HeadLen), extendDTO.TotalExtendBytes)
	payloadDTO.RawFrameHexLines = hexLines

	return &FrameSideAnatomyDTO{
		CommHead:     commHeadDTO,
		SessionHead:  sessDTO,
		ExtendHead:   extendDTO,
		Payload:      payloadDTO,
		SegmentCount: segCount,
	}, nil
}

const maxStandaloneStageUs int64 = 3_600_000_000 // 无往返耗时参考时单阶段合理上限 (1 小时)

// computeTimingBreakdown 仅基于服务端同机单调时间戳与权威往返耗时计算各阶段耗时，
// 绝不将 ClientSendTime 绝对时间戳或跨主机时间戳相减结果当作耗时。
func computeTimingBreakdown(
	rsp *crosrpc.RspHead,
	serverEnqueue *uint64,
	roundTripLatencyUs *int64,
) *TimingBreakdownUsDTO {
	if rsp == nil || rsp.ServerRecvTime == 0 || rsp.ServerSendTime == 0 || rsp.ServerSendTime < rsp.ServerRecvTime {
		return nil
	}

	var rttUs *int64
	maxReasonable := uint64(maxStandaloneStageUs)
	if roundTripLatencyUs != nil && *roundTripLatencyUs > 0 {
		v := *roundTripLatencyUs
		rttUs = &v
		extra := uint64(v) / 5
		if extra < 1000 {
			extra = 1000
		}
		maxReasonable = uint64(v) + extra
	} else if roundTripLatencyUs != nil && *roundTripLatencyUs == 0 {
		v := int64(0)
		rttUs = &v
		maxReasonable = 1000
	}

	rawProc := rsp.ServerSendTime - rsp.ServerRecvTime
	div := uint64(1000)
	if rsp.ServerRecvTime >= 1_000_000_000_000_000_000 {
		div = 1000
	} else if rsp.ServerRecvTime >= 1_500_000_000_000_000 && rsp.ServerRecvTime <= 2_500_000_000_000_000 && rawProc <= maxReasonable {
		div = 1
	}

	procUsU64 := rawProc / div
	if procUsU64 > maxReasonable {
		return nil
	}

	procUs := int64(procUsU64)
	if rttUs != nil && procUs > *rttUs {
		procUs = *rttUs
	}

	timing := &TimingBreakdownUsDTO{
		ServerProcessUs: &procUs,
	}

	if serverEnqueue != nil && *serverEnqueue >= rsp.ServerRecvTime && *serverEnqueue <= rsp.ServerSendTime {
		qUs := int64((*serverEnqueue - rsp.ServerRecvTime) / div)
		if qUs > procUs {
			qUs = procUs
		}
		execUs := procUs - qUs
		timing.QueueWaitUs = &qUs
		timing.ServerExecUs = &execUs
	} else {
		execUs := procUs
		timing.ServerExecUs = &execUs
	}

	if rttUs != nil {
		netUs := *rttUs - procUs
		if netUs < 0 {
			netUs = 0
		}
		timing.NetworkAndFramingUs = &netUs
	}

	return timing
}

func build16BAlignedHexLines(raw []byte, sessionHeadLen int, extendHeadLen int) []HexLineDTO {
	lines := make([]HexLineDTO, 0, (len(raw)+15)/16)
	n := len(raw)
	sessionEnd := 24 + sessionHeadLen
	extendEnd := sessionEnd + extendHeadLen

	for i := 0; i < n; i += 16 {
		chunkEnd := i + 16
		if chunkEnd > n {
			chunkEnd = n
		}
		chunk := raw[i:chunkEnd]

		var hexParts []string
		for idx, b := range chunk {
			hexParts = append(hexParts, fmt.Sprintf("%02x", b))
			if idx == 7 && len(chunk) > 8 {
				hexParts = append(hexParts, "")
			}
		}
		hexStr := strings.Join(hexParts, " ")

		var asciiBuilder strings.Builder
		for _, b := range chunk {
			if b >= 32 && b <= 126 {
				asciiBuilder.WriteByte(b)
			} else {
				asciiBuilder.WriteByte('.')
			}
		}

		region := "PAYLOAD"
		if i < 24 {
			region = "COMM_HEAD"
		} else if i < sessionEnd {
			region = "SESSION_HEAD"
		} else if i < extendEnd {
			region = "EXTEND_HEAD"
		}

		lines = append(lines, HexLineDTO{
			OffsetHex: fmt.Sprintf("%08x", i),
			HexCols:   hexStr,
			ASCIICols: asciiBuilder.String(),
			Region:    region,
		})
	}
	return lines
}

func formatHex(b []byte) string {
	parts := make([]string, len(b))
	for i, val := range b {
		parts[i] = fmt.Sprintf("%02X", val)
	}
	return strings.Join(parts, " ")
}

// RedecodeRpcRecord 按需使用当前生效的最新 Protobuf 版本对历史往返记录重新解码（按记录所属 product_id 隔离）
func RedecodeRpcRecord(
	ctx context.Context,
	db *gorm.DB,
	dec *decoder.Registry,
	recordID uint64,
	productID ...uint,
) (*PacketAnatomyDrawerDTO, error) {
	if db == nil || dec == nil {
		return nil, fmt.Errorf("db and dec are required")
	}

	var rec models.RpcRecord
	q := db.WithContext(ctx).Where("id = ?", recordID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&rec).Error; err != nil {
		return nil, fmt.Errorf("获取RPC 记录失败: %w", err)
	}

	payloadMap := make(map[string]interface{})
	var newSchemaID *uint64
	var newSchemaVer *int
	decodeStatus := decoder.DecodeStatusNoSchemaRawHex

	isMng := rec.ExchangeType == models.ExchangeMng
	var parsedReq *crosrpc.ParsedPacket
	if len(rec.RawReqPacket) > 0 {
		if p, err := crosrpc.ParsePacket(rec.RawReqPacket); err == nil && p != nil {
			parsedReq = p
			if p.Mng != nil || crosrpc.IsMngMsgType(p.Comm.MsgType) {
				isMng = true
			}
		} else if ch, cErr := crosrpc.ParseCommHead(rec.RawReqPacket); cErr == nil && crosrpc.IsMngMsgType(ch.MsgType) {
			isMng = true
		}
	}

	if isMng {
		payloadMap["req"] = nil
		payloadMap["rsp"] = nil
		decodeStatus = decoder.DecodeStatusMngRaw
		if rec.IsTruncated {
			decodeStatus = decoder.DecodeStatusTruncated
		}
	} else {
		if parsedReq != nil && parsedReq.Req != nil {
			payloadBytes := rec.RawReqPacket[parsedReq.PayloadOffset:]
			decRes := dec.DecodePayloadToJSONForProduct(rec.ProductID, parsedReq.Req.ServiceName, parsedReq.Req.Operation, crosrpc.MsgTypeReq, payloadBytes)
			decodeStatus = decRes.DecodeStatus
			newSchemaID = decRes.SchemaID
			newSchemaVer = decRes.SchemaVersion
			if len(decRes.JSONBytes) > 0 {
				var obj interface{}
				_ = json.Unmarshal(decRes.JSONBytes, &obj)
				payloadMap["req"] = obj
			}
		}

		if len(rec.RawRspPacket) > 0 {
			parsedRsp, err := crosrpc.ParsePacket(rec.RawRspPacket)
			if err == nil && parsedRsp != nil && parsedRsp.Rsp != nil {
				payloadBytes := rec.RawRspPacket[parsedRsp.PayloadOffset:]
				decRes := dec.DecodePayloadToJSONForProduct(rec.ProductID, parsedRsp.Rsp.ServiceName, parsedRsp.Rsp.Operation, crosrpc.MsgTypeRsp, payloadBytes)
				if decodeStatus == decoder.DecodeStatusNoSchemaRawHex {
					decodeStatus = decRes.DecodeStatus
				}
				if newSchemaID == nil {
					newSchemaID = decRes.SchemaID
					newSchemaVer = decRes.SchemaVersion
				}
				if len(decRes.JSONBytes) > 0 {
					var obj interface{}
					_ = json.Unmarshal(decRes.JSONBytes, &obj)
					payloadMap["rsp"] = obj
				}
			}
		}
	}

	pBytes, _ := json.Marshal(payloadMap)
	rec.PayloadJSON = datatypes.JSON(pBytes)
	rec.SchemaID = newSchemaID
	rec.SchemaVersion = newSchemaVer
	rec.DecodeStatus = decodeStatus

	updates := map[string]interface{}{
		"payload_json":   rec.PayloadJSON,
		"schema_id":      rec.SchemaID,
		"schema_version": rec.SchemaVersion,
		"decode_status":  rec.DecodeStatus,
	}
	if err := db.WithContext(ctx).Model(&models.RpcRecord{}).
		Where("id = ? AND created_at = ?", rec.ID, rec.CreatedAt).
		Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("更新重解码结果失败: %w", err)
	}

	return BuildPacketAnatomy(&rec, dec)
}

var _ = binary.BigEndian
