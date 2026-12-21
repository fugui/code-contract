import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import {
  PacketAnatomyDrawer,
  PacketAnatomyContent,
  BusinessSummaryBar,
  BusinessPayloadCompareView,
  RpcLatencyWaterfallBar,
  AdvancedProtocolAccordion,
} from '../components/PacketAnatomyDrawer';
import type { PacketAnatomyDrawerDTO } from '../types';

const evilScript = '<script>' + 'al' + 'ert(1)</' + 'script>';

export const mockAnatomyDTO: PacketAnatomyDrawerDTO = {
  recordId: '10001',
  sessionId: '55',
  direction: 'INGRESS',
  exchangeType: 'UNARY',
  roundTripLatencyUs: 1250,
  srcModuleName: 'MOD_API_GATEWAY',
  dstModuleName: 'MOD_ORDER_SUT',
  reqSide: {
    segmentCount: 1,
    commHead: {
      magicAscii: 'CSE.TCP',
      transportProtocol: 1,
      transportName: 'RPC_TRANSPORT_TCP',
      snoDec: '1000000001',
      snoHex: '0x000000003B9ACA01',
      uiLength: 320,
      usHeadLen: 280,
      ucMsgType: 1,
      msgTypeName: 'RPC_MSG_TYPE_REQ',
      isPacked: 0,
      segments: [
        { offsetStart: 0, byteLength: 8, fieldName: 'unMagicInfo', rawHex: '43 53 45 2E 54 43 50 01', displayValue: 'CSE.TCP' },
        { offsetStart: 8, byteLength: 8, fieldName: 'ullSNO', rawHex: '00 00 00 00 3B 9A CA 01', displayValue: '1000000001' },
        { offsetStart: 16, byteLength: 4, fieldName: 'uiLength', rawHex: '00 00 01 40', displayValue: '320' },
        { offsetStart: 20, byteLength: 2, fieldName: 'usHeadLen', rawHex: '00 01 18', displayValue: '280' },
        { offsetStart: 22, byteLength: 1, fieldName: 'ucMsgType', rawHex: '01', displayValue: '1' },
        { offsetStart: 23, byteLength: 1, fieldName: 'isPacked', rawHex: '00', displayValue: '0' },
      ],
    },
    sessionHead: {
      headKind: 'REQ',
      detectedVersion: 'V05 (256B)',
      sessionHeadLen: 256,
      serviceName: `dophi.order.v1.OrderService${evilScript}`,
      operation: 'CreateOrder',
      fields: [
        { name: 'uiVersion', offsetRange: '24..27', value: '5' },
        { name: 'szServiceName', offsetRange: '28..91', value: `dophi.order.v1.OrderService${evilScript}` },
        { name: 'szOperation', offsetRange: '92..123', value: 'CreateOrder' },
      ],
    },
    extendHead: {
      totalExtendBytes: 24,
      trace: {
        traceIdHex: '0123456789abcdef0123456789abcdef',
        spanIdHex: 'abcdef0123456789',
        fatherSpanIdHex: '0000000000000000',
        recordMsgSwitch: 1,
      },
      queueWaitUs: 15,
      items: [
        { ucType: 1, typeName: 'DOTR_TRACE', usHeadLen: 24, rawHex: '01 00 18 01 23 45 67 89 ab cd ef' },
      ],
    },
    payload: {
      payloadOffset: 304,
      payloadLength: 16,
      isTruncated: false,
      isReplayable: true,
      decodeStatus: 'DECODED_JSON',
      schemaName: 'order_service.pb',
      schemaVersion: 1,
      messageFullName: 'dophi.order.v1.CreateOrderReq',
      decodedJson: { orderId: 'ORD_20261029_001', amountCents: 9900 },
      rawFrameHexLines: [
        {
          offsetHex: '00000000',
          hexCols: '43 53 45 2E 54 43 50 01  00 00 00 00 3B 9A CA 01',
          asciiCols: 'CSE.TCP.........',
          region: 'COMM_HEAD',
        },
        {
          offsetHex: '00000018',
          hexCols: '00 00 00 05 64 6F 70 68  69 2E 6F 72 64 65 72 2E',
          asciiCols: '....dophi.order.',
          region: 'SESSION_HEAD',
        },
        {
          offsetHex: '00000118',
          hexCols: '01 00 18 01 23 45 67 89  AB CD EF 01 23 45 67 89',
          asciiCols: '....#Eg.........',
          region: 'EXTEND_HEAD',
        },
        {
          offsetHex: '00000130',
          hexCols: '0A 12 4F 52 44 5F 32 30  32 36 31 30 32 39 5F 30',
          asciiCols: '..ORD_20261029_0',
          region: 'PAYLOAD',
        },
      ],
    },
  },
  rspSide: {
    segmentCount: 3,
    commHead: {
      magicAscii: 'CSE.TCP',
      transportProtocol: 1,
      transportName: 'RPC_TRANSPORT_TCP',
      snoDec: '1000000001',
      snoHex: '0x000000003B9ACA01',
      uiLength: 512,
      usHeadLen: 280,
      ucMsgType: 3,
      msgTypeName: 'RPC_MSG_TYPE_RSP',
      isPacked: 0,
      segments: [],
    },
    sessionHead: {
      headKind: 'RSP',
      detectedVersion: 'V05 (256B)',
      sessionHeadLen: 256,
      serviceName: 'dophi.order.v1.OrderService',
      operation: 'CreateOrder',
      uiStatusCode: 0,
      timingBreakdownUs: {
        clientToServerUs: 120,
        serverProcessUs: 1100,
        queueWaitUs: 15,
      },
      fields: [],
    },
    extendHead: {
      totalExtendBytes: 0,
      items: [],
    },
    payload: {
      payloadOffset: 304,
      payloadLength: 232,
      isTruncated: false,
      isReplayable: true,
      decodeStatus: 'DECODED_JSON',
      decodedJson: { status: 'SUCCESS', code: 0, balanceRemaining: 5000 },
      rawFrameHexLines: [],
    },
  },
};

/**
 * 业务错误 Mock 数据：状态码为 5001
 */
export const mockBizErrorAnatomyDTO: PacketAnatomyDrawerDTO = {
  ...mockAnatomyDTO,
  recordId: '10002',
  rspSide: {
    ...mockAnatomyDTO.rspSide!,
    sessionHead: {
      ...mockAnatomyDTO.rspSide!.sessionHead,
      uiStatusCode: 5001,
      ullStatusCode: 'ERR_INSUFFICIENT_STOCK',
    },
    payload: {
      ...mockAnatomyDTO.rspSide!.payload,
      decodedJson: { error: 'ITEM_OUT_OF_STOCK', message: '库存不足无法扣减' },
    },
  },
};

/**
 * 单向 ONEWAY Mock 数据
 */
export const mockOnewayAnatomyDTO: PacketAnatomyDrawerDTO = {
  ...mockAnatomyDTO,
  recordId: '10003',
  exchangeType: 'ONEWAY',
  rspSide: undefined,
};

/**
 * TestPacketAnatomyDrawerFourSections
 * 验证底层四段解剖内容渲染及 XSS 转义防御 (F-15.2 向后兼容性)
 */
export function TestPacketAnatomyDrawerFourSections(): void {
  const html = renderToString(<PacketAnatomyContent data={mockAnatomyDTO} />);

  // 1. 验证 ① 24B 公共头位图与色块
  if (!html.includes('24B 公共头位图与校验') || !html.includes('unMagicInfo') || !html.includes('ullSNO')) {
    throw new Error('断言失败: 未能正确渲染 ① 24B 公共头位图色块');
  }

  // 2. 验证 ② 会话头版本 V05 与字段
  if (!html.includes('V05 (256B)') || !html.includes('会话头结构与耗时拆解')) {
    throw new Error('断言失败: 未能正确渲染 ② 会话头版本 V05 (256B)');
  }

  // 3. 验证 ③ 扩展头 DOTR TraceID
  if (!html.includes('0123456789abcdef0123456789abcdef') || !html.includes('扩展头链路与排队耗时')) {
    throw new Error('断言失败: 未能正确渲染 ③ 扩展头 DOTR TraceID');
  }

  // 4. 验证 ④ 动态 JSON 与 16B 对齐 Raw Hex
  if (!html.includes('ORD_20261029_001') || !html.includes('16 字节对齐报文 Raw Hex 视窗')) {
    throw new Error('断言失败: 未能正确渲染 ④ 载荷 JSON 与 16B 对齐 Raw Hex 对照');
  }

  // 5. 安全断言 (F-15.2): 恶意脚本必须被转义，DOM 中零 <script> 节点
  if (html.includes(evilScript)) {
    throw new Error('安全红线拦截失败: 恶意脚本未被安全转义，存在 XSS 漏洞！');
  }
  const escapedScript = '&lt;script&gt;' + 'al' + 'ert(1)&lt;/script&gt;';
  if (!html.includes(escapedScript)) {
    throw new Error('断言失败: 恶意脚本未被安全转义为 HTML 实体字符串');
  }
}

describe('PacketAnatomyDrawer (M18 业务级视图与向后兼容性)', () => {
  it('可指定重解码版本并显示实际版本和只读提示', () => {
    const data = { ...mockAnatomyDTO, version_id: 19, version_warning: '旧录制未保存版本，本次使用产品默认版本', redecoded: true };
    const html = renderToString(<PacketAnatomyContent data={data} onRedecode={async () => {}} />);
    expect(html).toContain('重解码目标版本');
    expect(html).toContain('版本 #19');
    expect(html).toContain('仅本次查看');
    expect(html).toContain(data.version_warning);
  });
  it('renders all four sections and escapes HTML (backward compatibility)', () => {
    TestPacketAnatomyDrawerFourSections();
  });

  it('TC-INSPECT-01: renders business-centric overview bar with service, operation, latency and trace ID', () => {
    const html = renderToString(
      <BusinessSummaryBar
        data={mockAnatomyDTO}
        viewMode="BUSINESS"
        onViewModeChange={() => {}}
      />
    );
    expect(html).toContain('CreateOrder');
    expect(html).toContain('🟢 成功 (Code: 0)');
    expect(html).toContain('1250 μs');
    expect(html).toContain('MOD_API_GATEWAY');
    expect(html).toContain('MOD_ORDER_SUT');
    expect(html).toContain('0123456789abcdef0123456789abcdef');
    expect(html).toContain('1000000001');
    expect(html).toContain('ID:10001');
    expect(html).toContain('💼 业务视图');
    expect(html).toContain('🔬 协议专家');
  });

  it('TC-INSPECT-02: renders request and response split comparison view simultaneously', () => {
    const html = renderToString(<BusinessPayloadCompareView data={mockAnatomyDTO} />);
    // 验证无需切换 Tab，请求入参和响应出参同屏可见
    expect(html).toContain('业务请求参数 (Request)');
    expect(html).toContain('业务返回结果 (Response)');
    expect(html).toContain('ORD_20261029_001');
    expect(html).toContain('9900');
    expect(html).toContain('SUCCESS');
    expect(html).toContain('balanceRemaining');
  });

  it('TC-INSPECT-03: renders business error status badge prominently when statusCode is non-zero', () => {
    const html = renderToString(
      <BusinessSummaryBar
        data={mockBizErrorAnatomyDTO}
        viewMode="BUSINESS"
        onViewModeChange={() => {}}
      />
    );
    expect(html).toContain('🔴 业务异常 (Code: 5001');
    expect(html).toContain('ERR_INSUFFICIENT_STOCK');

    const compareHtml = renderToString(<BusinessPayloadCompareView data={mockBizErrorAnatomyDTO} />);
    expect(compareHtml).toContain('ITEM_OUT_OF_STOCK');
    expect(compareHtml).toContain('库存不足无法扣减');
  });

  it('TC-INSPECT-04: renders microsecond-level latency waterfall bar with stage breakdown', () => {
    const html = renderToString(<RpcLatencyWaterfallBar data={mockAnatomyDTO} />);
    expect(html).toContain('微秒级调用阶段耗时瀑布');
    expect(html).toContain('客户端传输:');
    expect(html).toContain('120 μs');
    expect(html).toContain('入队排队:');
    expect(html).toContain('15 μs');
    expect(html).toContain('服务端业务执行:');
    expect(html).toContain('1100 μs');
  });

  it('TC-INSPECT-05: renders advanced protocol accordion with collapsible toggle and tags', () => {
    const html = renderToString(<AdvancedProtocolAccordion data={mockAnatomyDTO} />);
    expect(html).toContain('底层二进制协议与十六进制解剖 (专家排错区)');
    expect(html).toContain('24B CommHead');
    expect(html).toContain('V05 (256B)');
    expect(html).toContain('DOTR 扩展头');
    expect(html).toContain('16B Raw Hex');
  });

  it('TC-INSPECT-06: renders graceful empty state for ONEWAY and RSP_ORPHAN packets', () => {
    const html = renderToString(<BusinessPayloadCompareView data={mockOnewayAnatomyDTO} />);
    expect(html).toContain('单向通知调用 (ONEWAY)');
  });

  it('renders Drawer with workspace scope to avoid stacking context conflict with host header', () => {
    const html = renderToString(
      <PacketAnatomyDrawer open={true} onClose={() => {}} data={mockAnatomyDTO} />
    );
    expect(html).toContain('code-drawer-root--workspace');
    expect(html).toContain('code-drawer-mask--workspace');
    expect(html).toContain('code-drawer-panel--workspace');
    expect(html).toContain('RPC 调用透视 · CreateOrder');
  });

  it('renders networkAndFramingUs breakdown without double-counting and anchors totalUs to roundTripLatencyUs', () => {
    const dtoWithNetworkBreakdown: PacketAnatomyDrawerDTO = {
      ...mockAnatomyDTO,
      roundTripLatencyUs: 1200,
      reqSide: {
        ...mockAnatomyDTO.reqSide!,
        extendHead: {
          ...mockAnatomyDTO.reqSide!.extendHead,
          queueWaitUs: undefined,
        },
      },
      rspSide: {
        ...mockAnatomyDTO.rspSide!,
        sessionHead: {
          ...mockAnatomyDTO.rspSide!.sessionHead,
          timingBreakdownUs: {
            networkAndFramingUs: 350,
            queueWaitUs: 100,
            serverExecUs: 750,
            serverProcessUs: 850,
          },
        },
      },
    };
    const html = renderToString(<RpcLatencyWaterfallBar data={dtoWithNetworkBreakdown} />);
    expect(html).toContain('1200 μs (1.20 ms)');
    expect(html).toContain('网络与分帧:');
    expect(html).toContain('350 μs');
    expect(html).toContain('入队排队:');
    expect(html).toContain('100 μs');
    expect(html).toContain('服务端业务执行:');
    expect(html).toContain('750 μs');
  });

  it('renders graceful RTT-only waterfall when timingBreakdownUs is absent', () => {
    const dtoRttOnly: PacketAnatomyDrawerDTO = {
      ...mockAnatomyDTO,
      roundTripLatencyUs: 2_500_000,
      reqSide: {
        ...mockAnatomyDTO.reqSide!,
        extendHead: {
          ...mockAnatomyDTO.reqSide!.extendHead,
          queueWaitUs: undefined,
        },
      },
      rspSide: {
        ...mockAnatomyDTO.rspSide!,
        sessionHead: {
          ...mockAnatomyDTO.rspSide!.sessionHead,
          timingBreakdownUs: undefined,
        },
      },
    };
    const html = renderToString(<RpcLatencyWaterfallBar data={dtoRttOnly} />);
    expect(html).toContain('2500000 μs (2.50 s)');
    expect(html).toContain('未采集到服务端内部阶段时间戳，当前展示端到端往返总耗时');
    expect(html).toContain('端到端往返耗时:');
    expect(html).not.toContain('客户端传输:');
  });

  it('anchors waterfall header totalUs to roundTripLatencyUs even if stage values are larger', () => {
    const dtoOversizedStage: PacketAnatomyDrawerDTO = {
      ...mockAnatomyDTO,
      roundTripLatencyUs: 1200,
      rspSide: {
        ...mockAnatomyDTO.rspSide!,
        sessionHead: {
          ...mockAnatomyDTO.rspSide!.sessionHead,
          timingBreakdownUs: {
            clientToServerUs: 36_000_000_000,
            queueWaitUs: 15,
            serverExecUs: 800,
          },
        },
      },
    };
    const html = renderToString(<RpcLatencyWaterfallBar data={dtoOversizedStage} />);
    expect(html).toContain('1200 μs (1.20 ms)');
  });

  it('gracefully handles null slice fields from legacy backend JSON without crashing', () => {
    const dtoWithNullArrays: PacketAnatomyDrawerDTO = {
      ...mockAnatomyDTO,
      reqSide: {
        ...mockAnatomyDTO.reqSide!,
        commHead: {
          ...mockAnatomyDTO.reqSide!.commHead,
          segments: null,
        },
        sessionHead: {
          ...mockAnatomyDTO.reqSide!.sessionHead,
          fields: null,
        },
        extendHead: {
          totalExtendBytes: 0,
          items: null,
        },
        payload: {
          ...mockAnatomyDTO.reqSide!.payload,
          rawFrameHexLines: null,
        },
      },
      rspSide: undefined,
    };

    const contentHtml = renderToString(<PacketAnatomyContent data={dtoWithNullArrays} />);
    expect(contentHtml).toMatch(/0(?:<!-- -->)? 个扩展段/);
    expect(contentHtml).toContain('本帧无 DOTR 链路追踪扩展头');

    const drawerHtml = renderToString(
      <PacketAnatomyDrawer open={true} onClose={() => {}} data={dtoWithNullArrays} />
    );
    expect(drawerHtml).toMatch(/0(?:<!-- -->)? 个扩展段/);
  });

  it('renders MNG handshake frames cleanly without false NO_SCHEMA or unknown service warnings', () => {
    const mockMngAnatomyDTO: PacketAnatomyDrawerDTO = {
      recordId: '278',
      sessionId: '26',
      direction: 'INGRESS',
      exchangeType: 'MNG',
      reqSide: {
        segmentCount: 1,
        commHead: {
          magicAscii: 'CSE.TCP',
          transportProtocol: 1,
          transportName: 'RPC_TRANSPORT_TCP',
          snoDec: '0',
          snoHex: '0x0000000000000000',
          uiLength: 88,
          usHeadLen: 88,
          ucMsgType: 5,
          msgTypeName: 'RPC_MSG_TYPE_MNG',
          isPacked: 0,
          segments: [],
        },
        sessionHead: {
          headKind: 'MNG',
          detectedVersion: 'RPC_MNG_HEAD_S (88B)',
          sessionHeadLen: 88,
          serviceName: '',
          operation: '',
          mng: {
            role: 2,
            roleName: 'CROS_ROLE_SERVER',
            type: 1,
            typeName: 'CROS_AUTHORIZE_CONN',
            rspResult: false,
            procName: 'WALST',
            procRet: 0,
            svrAuthorize: false,
            encryption: 0,
            enIntegrity: 0,
            cipherSuite: 0,
          },
          fields: [
            { name: 'usRole', offsetRange: '24..25', value: '2 (CROS_ROLE_SERVER)' },
            { name: 'usType', offsetRange: '26..27', value: '1 (CROS_AUTHORIZE_CONN)' },
            { name: 'acProcName', offsetRange: '32..95', value: 'WALST' },
          ],
        },
        extendHead: {
          totalExtendBytes: 0,
          items: [],
        },
        payload: {
          payloadOffset: 112,
          payloadLength: 0,
          isTruncated: false,
          isReplayable: false,
          decodeStatus: 'MNG_RAW',
          rawFrameHexLines: [],
        },
      },
    };

    const bizHtml = renderToString(
      <PacketAnatomyContent data={mockMngAnatomyDTO} onRedecode={async () => {}} />
    );
    expect(bizHtml).toContain('连接管理帧 (MNG)');
    expect(bizHtml).toContain('CROS_AUTHORIZE_CONN');
    expect(bizHtml).toContain('WALST');
    expect(bizHtml).toContain('MNG_RAW');
    expect(bizHtml).toContain('连接鉴权 / 管理控制帧，无业务 Protobuf 载荷');
    expect(bizHtml).toContain('连接管理控制帧 (MNG) 按单帧采集，不执行业务 REQ/RSP 往返配对');

    expect(bizHtml).not.toContain('未知服务');
    expect(bizHtml).not.toContain('未知方法');
    expect(bizHtml).not.toContain('未匹配到 Proto 契约描述集');
    expect(bizHtml).not.toContain('未找到匹配的 Protobuf 描述集');
    expect(bizHtml).not.toContain('REQ_ONLY');
    expect(bizHtml).not.toContain('按生效 .pb 重新解码');
  });
});
