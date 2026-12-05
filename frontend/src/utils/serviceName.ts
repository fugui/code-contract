/** CROS RPC 与 CSG 64B 服务名缓冲区的最大有效字节长度（63B + '\0'） */
export const MAX_RUNTIME_SERVICE_NAME_BYTES = 63;

const RUNTIME_PID_SUFFIX_PATTERN = /^(.+-\d+)-(\d+)$/;

const utf8Encoder = new TextEncoder();

/** 现网「<服务名>-<实例名>」运行期服务名的结构化拆解结果 */
export interface ParsedServiceName {
  raw: string;
  normalized: string;
  baseServiceName: string;
  shortServiceName: string;
  instanceName: string;
  hasInstanceSuffix: boolean;
  isFullProtoFormat: boolean;
  isDefaultInstance: boolean;
}

/** 裁剪空白并剥离末尾 -<instIdx>-<pid> 中的 PID 后缀 */
export function stripRuntimePIDSuffix(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) {
    return '';
  }
  const match = RUNTIME_PID_SUFFIX_PATTERN.exec(trimmed);
  if (match && match[1]) {
    return match[1];
  }
  return trimmed;
}

/** 按现网「<服务名>-<实例名>」规范拆解运行期服务名（与 Go 端 ParseRuntimeServiceName 严格对等） */
export function parseRuntimeServiceName(raw: string): ParsedServiceName {
  const trimmed = raw.trim();
  if (!trimmed) {
    return {
      raw: '',
      normalized: '',
      baseServiceName: '',
      shortServiceName: '',
      instanceName: '',
      hasInstanceSuffix: false,
      isFullProtoFormat: false,
      isDefaultInstance: false,
    };
  }

  const normalized = stripRuntimePIDSuffix(trimmed);

  let baseServiceName = normalized;
  let instanceName = '';
  let hasInstanceSuffix = false;
  const idx = normalized.indexOf('-');
  if (idx > 0 && idx < normalized.length - 1) {
    baseServiceName = normalized.slice(0, idx);
    instanceName = normalized.slice(idx + 1);
    hasInstanceSuffix = true;
  }

  const dotIdx = baseServiceName.lastIndexOf('.');
  const shortServiceName =
    dotIdx >= 0 && dotIdx + 1 < baseServiceName.length
      ? baseServiceName.slice(dotIdx + 1)
      : baseServiceName;

  const isFullProtoFormat =
    baseServiceName.includes('.') &&
    !baseServiceName.startsWith('.') &&
    !baseServiceName.endsWith('.') &&
    !baseServiceName.includes('..') &&
    !/[ \t\r\n]/.test(baseServiceName);

  const isDefaultInstance =
    hasInstanceSuffix &&
    shortServiceName !== '' &&
    instanceName.toLowerCase() === shortServiceName.toLowerCase();

  return {
    raw,
    normalized,
    baseServiceName,
    shortServiceName,
    instanceName,
    hasInstanceSuffix,
    isFullProtoFormat,
    isDefaultInstance,
  };
}

/** 计算字符串 UTF-8 字节长度（用于 CROS 63B 线网长度预算实时校验） */
export function getUtf8ByteLength(value: string): number {
  return utf8Encoder.encode(value).length;
}

/** 生成多实现运行期推荐发布名：默认采用现网短名 <ShortServiceName>-<ImplKey>，可选带包全名 */
export function buildSuggestedPublishedName(
  contractSvcName: string,
  implKey: string,
  useFullProto = false
): string {
  const cleanContract = contractSvcName.trim();
  if (!cleanContract) {
    return '';
  }
  const dotIdx = cleanContract.lastIndexOf('.');
  const shortSvc =
    dotIdx >= 0 && dotIdx + 1 < cleanContract.length
      ? cleanContract.slice(dotIdx + 1)
      : cleanContract;
  const base = useFullProto ? cleanContract : shortSvc;
  const cleanKey = implKey.trim();
  if (!cleanKey) {
    return base;
  }
  return `${base}-${cleanKey}`;
}
