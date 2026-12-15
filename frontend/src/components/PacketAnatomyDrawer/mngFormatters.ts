import type { MngHeadSummaryDTO, PacketAnatomyDrawerDTO, RpcRecordSummary } from '../../types';

const MNG_TYPE_LABELS: Record<string, string> = {
  CROS_MNG_MSG_BASE_TYPE: '基础管理消息',
  CROS_AUTHORIZE_CONN: '连接鉴权',
  CROS_AUTHORIZE_SVRNAME: '服务级鉴权',
  CROS_AUTHORIZE_API: 'API 级鉴权',
};

/** 将 MNG 枚举名转换为可读中文标签 */
export function formatMngTypeLabel(typeName?: string): string {
  if (!typeName) return '连接管理帧';
  return MNG_TYPE_LABELS[typeName] ?? typeName;
}

/** 判断解剖 DTO 是否属于 MNG 管理/控制帧 */
export function isMngAnatomyData(data?: PacketAnatomyDrawerDTO | null): boolean {
  if (!data) return false;
  return (
    data.exchangeType === 'MNG' ||
    data.reqSide?.sessionHead.headKind === 'MNG' ||
    data.reqSide?.payload.decodeStatus === 'MNG_RAW'
  );
}

/** 生成 MNG 报文解剖抽屉标题与副标题 */
export function getMngDisplayTitle(data: PacketAnatomyDrawerDTO): {
  title: string;
  subtitle: string;
  mng?: MngHeadSummaryDTO;
} {
  const mng = data.reqSide?.sessionHead.mng;
  if (mng) {
    const label = formatMngTypeLabel(mng.typeName);
    const kind = mng.rspResult ? '应答' : '请求';
    const procPart = mng.procName ? ` · ${mng.procName}` : '';
    return {
      title: `${label} (${mng.typeName})`,
      subtitle: `${kind}${procPart}`,
      mng,
    };
  }
  const msgTypeName = data.reqSide?.commHead.msgTypeName || 'RPC_MSG_TYPE_MNG';
  return {
    title: '连接管理 / 控制帧 (MNG)',
    subtitle: msgTypeName,
  };
}

/** 为调用树与流水表格中的 MNG 记录生成可读主/副标签，不向后端伪造契约名 */
export function formatMngRecordLabels(record: RpcRecordSummary): {
  primaryLabel: string;
  secondaryLabel: string;
} {
  const typeLabel = formatMngTypeLabel(record.mng_type_name);
  let phaseLabel = '';
  if (record.mng_rsp_result !== undefined) {
    phaseLabel = record.mng_rsp_result ? ' (应答)' : ' (请求)';
  }
  const primaryLabel = `${typeLabel}${phaseLabel}`;
  const secondaryParts: string[] = [];
  if (record.mng_type_name) {
    secondaryParts.push(record.mng_type_name);
  } else {
    secondaryParts.push('CROS RPC 控制帧');
  }
  if (record.mng_proc_name) {
    secondaryParts.push(`进程: ${record.mng_proc_name}`);
  }
  return {
    primaryLabel,
    secondaryLabel: secondaryParts.join(' · '),
  };
}
