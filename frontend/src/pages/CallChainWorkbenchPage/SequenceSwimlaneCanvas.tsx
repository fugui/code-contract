import React, { useMemo, useState } from 'react';
import type {
  CallChainSequenceDTO,
  ParameterLineageEdgeDTO,
  SequenceStepDTO,
} from '../../types';
import { formatEventWindowBadge } from './eventTimingUtils';

interface SequenceSwimlaneCanvasProps {
  sequence: CallChainSequenceDTO;
  selectedStepIndex?: number;
  onSelectStep: (step: SequenceStepDTO) => void;
  toolbarExtra?: React.ReactNode;
}

export interface LineageArcGroup {
  groupKey: string;
  fromRow: number;
  toRow: number;
  fromStepIndex: number;
  toStepIndex: number;
  fromOperation: string;
  toOperation: string;
  direction: 'down' | 'up';
  items: ParameterLineageEdgeDTO[];
  pillText: string;
  tooltip: string;
  lane: number;
}

export interface LineageArcGeometry {
  group: LineageArcGroup;
  y1: number;
  y2: number;
  anchorX: number;
  ctrlX: number;
  apexX: number;
  pillX: number;
  pillY: number;
  pillWidth: number;
  pillHeight: number;
  pillCenterY: number;
  color: string;
  markerEnd: string;
}

export interface LineageLayoutResult {
  anchorX: number;
  participantStartX: number;
  canvasBottom: number;
  arcs: LineageArcGeometry[];
}

const truncateLabel = (text: string, maxLen: number): string => {
  if (!text) return '';
  return text.length > maxLen ? `${text.slice(0, maxLen - 1)}…` : text;
};

const estimatePillWidth = (pillText: string): number => {
  let textWidth = 0;
  for (let i = 0; i < pillText.length; i += 1) {
    textWidth += pillText.charCodeAt(i) > 127 ? 11 : 6.8;
  }
  // 左侧方向图标 (12px) + 左右内边距 (18px)
  return Math.max(48, Math.ceil(textWidth + 30));
};

/**
 * 将平铺的 parameter_lineages 过滤自环与重复边后，按有向步骤对聚合，并执行区间着色分配不重叠轨道
 */
export const buildLineageArcGroups = (
  steps: SequenceStepDTO[],
  lineages: ParameterLineageEdgeDTO[]
): LineageArcGroup[] => {
  if (!steps.length || !lineages.length) {
    return [];
  }

  const recordToStep = new Map<string, { row: number; step: SequenceStepDTO }>();
  steps.forEach((step, row) => {
    recordToStep.set(step.record.id, { row, step });
    if (step.stitched_ingress_record?.id) {
      recordToStep.set(step.stitched_ingress_record.id, { row, step });
    }
    if (step.step_kind === 'CONTRACT_EVENT' && step.event?.id) {
      recordToStep.set(`event:${step.event.id}`, { row, step });
    }
  });

  const groupMap = new Map<
    string,
    {
      fromRow: number;
      toRow: number;
      fromStep: SequenceStepDTO;
      toStep: SequenceStepDTO;
      items: ParameterLineageEdgeDTO[];
      seenKeys: Set<string>;
    }
  >();

  lineages.forEach((edge) => {
    const fromInfo = recordToStep.get(edge.from_record_id);
    const toInfo = recordToStep.get(edge.to_record_id);
    if (!fromInfo || !toInfo || fromInfo.row === toInfo.row) {
      return;
    }

    const groupKey = `${fromInfo.step.step_index}->${toInfo.step.step_index}`;
    let entry = groupMap.get(groupKey);
    if (!entry) {
      entry = {
        fromRow: fromInfo.row,
        toRow: toInfo.row,
        fromStep: fromInfo.step,
        toStep: toInfo.step,
        items: [],
        seenKeys: new Set<string>(),
      };
      groupMap.set(groupKey, entry);
    }

    const itemKey = `${edge.from_field_path}::${edge.to_field_path}::${edge.sample_value}`;
    if (!entry.seenKeys.has(itemKey)) {
      entry.seenKeys.add(itemKey);
      entry.items.push(edge);
    }
  });

  const groups: LineageArcGroup[] = [];
  groupMap.forEach((entry, groupKey) => {
    if (entry.items.length === 0) return;
    const first = entry.items[0];
    const pillText =
      entry.items.length === 1
        ? truncateLabel(first.sample_value, 14)
        : `${truncateLabel(first.sample_value, 12)} +${entry.items.length - 1}`;
    const tooltip = entry.items
      .map(
        (item) =>
          `S${entry.fromStep.step_index} ${item.from_field_path} ➔ S${entry.toStep.step_index} ${item.to_field_path} = ${item.sample_value}`
      )
      .join('\n');

    groups.push({
      groupKey,
      fromRow: entry.fromRow,
      toRow: entry.toRow,
      fromStepIndex: entry.fromStep.step_index,
      toStepIndex: entry.toStep.step_index,
      fromOperation: entry.fromStep.record.operation,
      toOperation: entry.toStep.record.operation,
      direction: entry.fromRow < entry.toRow ? 'down' : 'up',
      items: entry.items,
      pillText,
      tooltip,
      lane: 0,
    });
  });

  // 按跨度升序、起点升序、下行优先排序后进行贪心区间着色
  groups.sort((a, b) => {
    const spanA = Math.abs(a.toRow - a.fromRow);
    const spanB = Math.abs(b.toRow - b.fromRow);
    if (spanA !== spanB) return spanA - spanB;

    const minA = Math.min(a.fromRow, a.toRow);
    const minB = Math.min(b.fromRow, b.toRow);
    if (minA !== minB) return minA - minB;

    if (a.direction !== b.direction) {
      return a.direction === 'down' ? -1 : 1;
    }
    return a.groupKey.localeCompare(b.groupKey);
  });

  const laneIntervals: Array<Array<{ min: number; max: number }>> = [];
  groups.forEach((g) => {
    const minRow = Math.min(g.fromRow, g.toRow);
    const maxRow = Math.max(g.fromRow, g.toRow);
    let assignedLane = -1;

    for (let laneIdx = 0; laneIdx < laneIntervals.length; laneIdx += 1) {
      const hasOverlap = laneIntervals[laneIdx].some(
        (interval) => Math.max(minRow, interval.min) < Math.min(maxRow, interval.max)
      );
      if (!hasOverlap) {
        assignedLane = laneIdx;
        laneIntervals[laneIdx].push({ min: minRow, max: maxRow });
        break;
      }
    }

    if (assignedLane === -1) {
      assignedLane = laneIntervals.length;
      laneIntervals.push([{ min: minRow, max: maxRow }]);
    }
    g.lane = assignedLane;
  });

  return groups;
};

interface PlacedBox {
  x: number;
  y: number;
  w: number;
  h: number;
}

const boxesOverlap = (a: PlacedBox, b: PlacedBox, padX: number, padY: number): boolean =>
  a.x < b.x + b.w + padX &&
  a.x + a.w + padX > b.x &&
  a.y < b.y + b.h + padY &&
  a.y + a.h + padY > b.y;

/**
 * 为已分轨的血缘弧线与胶囊标签计算绝对几何坐标，确保零左边界裁切与零胶囊重叠
 */
export const layoutLineageGeometry = (
  groups: LineageArcGroup[],
  stepRowYList: number[],
  minCanvasBottom: number
): LineageLayoutResult => {
  const defaultMargin = 32;
  if (!groups.length || !stepRowYList.length) {
    return {
      anchorX: 0,
      participantStartX: defaultMargin,
      canvasBottom: minCanvasBottom,
      arcs: [],
    };
  }

  const baseArcDepth = 42;
  const laneGap = 38;
  const pillHeight = 20;
  const pillGapFromApex = 8;
  const leftEdgeMargin = 20;
  const padX = 6;
  const padY = 6;

  // 统计同一对无向行区间是否同时存在上/下行弧线，以便胶囊垂直错开
  const spanDirs = new Map<string, Set<'down' | 'up'>>();
  groups.forEach((g) => {
    const key = `${Math.min(g.fromRow, g.toRow)}-${Math.max(g.fromRow, g.toRow)}`;
    let set = spanDirs.get(key);
    if (!set) {
      set = new Set<'down' | 'up'>();
      spanDirs.set(key, set);
    }
    set.add(g.direction);
  });

  const placedBoxes: PlacedBox[] = [];
  const relativeItems: Array<{
    group: LineageArcGroup;
    y1: number;
    y2: number;
    ctrlRelX: number;
    apexRelX: number;
    pillRelX: number;
    pillY: number;
    pillWidth: number;
  }> = [];

  groups.forEach((group) => {
    const y1 = stepRowYList[group.fromRow];
    const y2 = stepRowYList[group.toRow];
    if (y1 === undefined || y2 === undefined) return;

    const depth = baseArcDepth + group.lane * laneGap;
    const apexRelX = -depth;
    // 三次贝塞尔 M x0 y1 C cx y1, cx y2, x0 y2 在 t=0.5 处的水平偏移为 0.75 * (cx - x0)
    const ctrlRelX = -depth / 0.75;
    const pillWidth = estimatePillWidth(group.pillText);

    const spanKey = `${Math.min(group.fromRow, group.toRow)}-${Math.max(group.fromRow, group.toRow)}`;
    const dirs = spanDirs.get(spanKey);
    let tPos = 0.5;
    if (dirs && dirs.size > 1) {
      tPos = group.direction === 'down' ? 0.36 : 0.64;
    }

    const baseCenterY = y1 + (y2 - y1) * tPos;
    let candidateX = apexRelX - pillGapFromApex - pillWidth;
    let candidateY = baseCenterY - pillHeight / 2;

    const minAllowedY = Math.max(76, Math.min(y1, y2) - 14);
    const maxAllowedY = Math.max(y1, y2) + 14;

    const hasAnyOverlap = (x: number, y: number): boolean => {
      const probe: PlacedBox = { x, y, w: pillWidth, h: pillHeight };
      return placedBoxes.some((b) => boxesOverlap(probe, b, padX, padY));
    };

    if (hasAnyOverlap(candidateX, candidateY)) {
      let resolved = false;
      for (let step = 1; step <= 6 && !resolved; step += 1) {
        const delta = step * (pillHeight + padY);
        const downY = baseCenterY + delta - pillHeight / 2;
        if (downY <= maxAllowedY && !hasAnyOverlap(candidateX, downY)) {
          candidateY = downY;
          resolved = true;
          break;
        }
        const upY = baseCenterY - delta - pillHeight / 2;
        if (upY >= minAllowedY && !hasAnyOverlap(candidateX, upY)) {
          candidateY = upY;
          resolved = true;
          break;
        }
      }

      // 垂直方向饱和时向左微调避免重叠
      let safetyShift = 0;
      while (!resolved && hasAnyOverlap(candidateX, candidateY) && safetyShift < 24) {
        candidateX -= 18;
        safetyShift += 1;
      }
    }

    placedBoxes.push({ x: candidateX, y: candidateY, w: pillWidth, h: pillHeight });
    relativeItems.push({
      group,
      y1,
      y2,
      ctrlRelX,
      apexRelX,
      pillRelX: candidateX,
      pillY: candidateY,
      pillWidth,
    });
  });

  if (relativeItems.length === 0) {
    return {
      anchorX: 0,
      participantStartX: defaultMargin,
      canvasBottom: minCanvasBottom,
      arcs: [],
    };
  }

  const minRelX = Math.min(
    ...relativeItems.map((item) => Math.min(item.pillRelX, item.apexRelX))
  );
  const anchorX = Math.max(100, leftEdgeMargin - minRelX);
  const participantStartX = anchorX + 32;
  const maxPillBottom = Math.max(...relativeItems.map((item) => item.pillY + pillHeight + 24));
  const canvasBottom = Math.max(minCanvasBottom, maxPillBottom);

  const arcs: LineageArcGeometry[] = relativeItems.map((item) => {
    const isDown = item.group.direction === 'down';
    return {
      group: item.group,
      y1: item.y1,
      y2: item.y2,
      anchorX,
      ctrlX: anchorX + item.ctrlRelX,
      apexX: anchorX + item.apexRelX,
      pillX: anchorX + item.pillRelX,
      pillY: item.pillY,
      pillWidth: item.pillWidth,
      pillHeight,
      pillCenterY: item.pillY + pillHeight / 2,
      color: isDown ? 'var(--color-warning)' : 'var(--color-info)',
      markerEnd: isDown ? 'url(#arrow-lineage-down)' : 'url(#arrow-lineage-up)',
    };
  });

  return {
    anchorX,
    participantStartX,
    canvasBottom,
    arcs,
  };
};

export const SequenceSwimlaneCanvas: React.FC<SequenceSwimlaneCanvasProps> = ({
  sequence,
  selectedStepIndex,
  onSelectStep,
  toolbarExtra,
}) => {
  const [showLineage, setShowLineage] = useState(true);
  const [showContractEvents, setShowContractEvents] = useState(true);
  const [hoveredGroupKey, setHoveredGroupKey] = useState<string | null>(null);
  const [activeGroupKey, setActiveGroupKey] = useState<string | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);

  const rawSteps = useMemo(() => sequence?.steps ?? [], [sequence?.steps]);
  const eventStepTotal = useMemo(
    () => rawSteps.filter((s) => s.step_kind === 'CONTRACT_EVENT').length,
    [rawSteps]
  );
  const steps = useMemo(
    () =>
      showContractEvents
        ? rawSteps
        : rawSteps.filter((s) => s.step_kind !== 'CONTRACT_EVENT'),
    [rawSteps, showContractEvents]
  );
  const participants = useMemo(() => {
    const all = sequence?.participants || [];
    if (showContractEvents || eventStepTotal === 0) return all;
    const used = new Set<string>();
    steps.forEach((s) => {
      used.add(s.from_participant);
      used.add(s.to_participant);
    });
    return all.filter((p) => used.has(p.participant_key));
  }, [sequence?.participants, showContractEvents, eventStepTotal, steps]);
  const parameter_lineages = useMemo(
    () => sequence?.parameter_lineages ?? [],
    [sequence?.parameter_lineages]
  );

  const colWidth = 180;
  const colMargin = 32;
  const headerHeight = 70;
  const stepRowHeight = 85;
  const paddingBottom = 60;

  const arcGroups = useMemo(
    () => buildLineageArcGroups(steps, parameter_lineages),
    [steps, parameter_lineages]
  );

  const effectiveEdgeCount = useMemo(
    () => arcGroups.reduce((sum, g) => sum + g.items.length, 0),
    [arcGroups]
  );

  const stepRowYList = useMemo(
    () => steps.map((_, idx) => headerHeight + idx * stepRowHeight + stepRowHeight / 2),
    [steps]
  );

  const minCanvasHeight = headerHeight + steps.length * stepRowHeight + paddingBottom;

  const lineageLayout = useMemo(() => {
    if (!showLineage || arcGroups.length === 0) {
      return {
        anchorX: 0,
        participantStartX: colMargin,
        canvasBottom: minCanvasHeight,
        arcs: [],
      };
    }
    return layoutLineageGeometry(arcGroups, stepRowYList, minCanvasHeight);
  }, [showLineage, arcGroups, stepRowYList, minCanvasHeight]);

  if (participants.length === 0 || steps.length === 0) {
    return (
      <div className="code-sequence-state-box">
        暂无可绘制的时序泳道数据
      </div>
    );
  }

  const { anchorX, participantStartX, canvasBottom: totalHeight, arcs } = lineageLayout;
  const totalWidth = Math.max(480, participantStartX + participants.length * colWidth + colMargin);

  const participantXMap = new Map<string, number>();
  participants.forEach((p, idx) => {
    participantXMap.set(p.participant_key, participantStartX + idx * colWidth + colWidth / 2);
  });

  const highlightedKey = hoveredGroupKey || activeGroupKey;
  const highlightedArc = arcs.find((a) => a.group.groupKey === highlightedKey);
  const detailGroups = activeGroupKey
    ? arcGroups.filter((g) => g.groupKey === activeGroupKey)
    : arcGroups;

  const involvedRows = new Set<number>();
  arcs.forEach((a) => {
    involvedRows.add(a.group.fromRow);
    involvedRows.add(a.group.toRow);
  });

  const handleArcClick = (groupKey: string) => {
    if (activeGroupKey === groupKey && detailOpen) {
      setActiveGroupKey(null);
      setDetailOpen(false);
    } else {
      setActiveGroupKey(groupKey);
      setDetailOpen(true);
    }
  };

  return (
    <div className="code-sequence-swimlane-container">
      {/* 顶部工具栏 */}
      <div className="code-sequence-toolbar">
        <div className="code-sequence-toolbar-left">
          <span
            className="code-sequence-toolbar-title"
            title="RPC 按 DOTR 因果树序排列，异步契约事件按发生时刻插入对应位置"
          >
            全链路时序泳道图 (DOTR 因果时序)
          </span>
          <span className="code-sequence-toolbar-meta">
            {`总耗时: ${sequence.total_duration_us ?? 0}µs · 步骤: ${steps.length}步`}
          </span>
        </div>
        <div className="code-sequence-toolbar-right">
          {eventStepTotal > 0 && (
            <label className="code-sequence-lineage-toggle">
              <input
                type="checkbox"
                checked={showContractEvents}
                onChange={(e) => setShowContractEvents(e.target.checked)}
                data-testid="toggle-show-contract-events"
              />
              <span>{`⚡ 契约事件 (${eventStepTotal} 步)`}</span>
            </label>
          )}
          <label className="code-sequence-lineage-toggle">
            <input
              type="checkbox"
              checked={showLineage}
              onChange={(e) => setShowLineage(e.target.checked)}
              data-testid="toggle-show-lineage"
            />
            <span>{`显示参数传递血缘 (${effectiveEdgeCount} 处)`}</span>
          </label>
          {showLineage && arcGroups.length > 0 && (
            <div className="code-sequence-lineage-legend">
              <span className="code-sequence-legend-item code-sequence-legend-item--down">
                ↓ 向下传递
              </span>
              <span className="code-sequence-legend-item code-sequence-legend-item--up">
                ↑ 结果回流
              </span>
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                onClick={() => {
                  if (detailOpen) {
                    setDetailOpen(false);
                    setActiveGroupKey(null);
                  } else {
                    setActiveGroupKey(null);
                    setDetailOpen(true);
                  }
                }}
                data-testid="toggle-lineage-detail"
              >
                {detailOpen ? '收起血缘明细' : `血缘明细 (${arcGroups.length}组)`}
              </button>
            </div>
          )}
          {toolbarExtra}
        </div>
      </div>

      {/* SVG 画布 */}
      <div className="code-sequence-svg-scroll-area">
        <svg
          width={totalWidth}
          height={totalHeight}
          viewBox={`0 0 ${totalWidth} ${totalHeight}`}
          className="code-sequence-svg"
          data-testid="sequence-svg-canvas"
        >
          <defs>
            <marker
              id="arrow-solid"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1 L 8 5 L 0 9 z" fill="var(--color-primary)" />
            </marker>
            <marker
              id="arrow-dashed"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1 L 8 5 L 0 9 z" fill="var(--color-text-secondary)" />
            </marker>
            <marker
              id="arrow-error"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1 L 8 5 L 0 9 z" fill="var(--color-danger)" />
            </marker>
            <marker
              id="arrow-event"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1 L 8 5 L 0 9 z" fill="var(--color-accent, #8b5cf6)" />
            </marker>
            <marker
              id="arrow-lineage-down"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--color-warning)" />
            </marker>
            <marker
              id="arrow-lineage-up"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--color-info)" />
            </marker>
          </defs>

          {/* 1. 参与者泳道标题框与生命线 */}
          {participants.map((p, idx) => {
            const centerX = participantStartX + idx * colWidth + colWidth / 2;
            const boxWidth = colWidth - 20;
            const boxX = centerX - boxWidth / 2;
            const rawSub = p.subtitle || p.kind;

            return (
              <g key={p.participant_key} className="code-seq-participant-group">
                <line
                  x1={centerX}
                  y1={headerHeight}
                  x2={centerX}
                  y2={totalHeight - 20}
                  stroke="var(--color-border-primary)"
                  strokeWidth="1.5"
                  strokeDasharray="4 4"
                />
                <rect
                  x={boxX}
                  y={10}
                  width={boxWidth}
                  height={headerHeight - 20}
                  rx={6}
                  fill="var(--color-bg-elevated)"
                  stroke={
                    p.kind === 'EVENT_BROKER'
                      ? 'var(--color-accent, #8b5cf6)'
                      : 'var(--color-border-primary)'
                  }
                  strokeWidth="1.5"
                  strokeDasharray={p.kind === 'EVENT_BROKER' ? '4 2' : undefined}
                />
                <text
                  x={centerX}
                  y={30}
                  textAnchor="middle"
                  fontSize="12"
                  fontWeight="600"
                  fill="var(--color-text-primary)"
                >
                  <title>{p.title}</title>
                  {truncateLabel(p.title, 20)}
                </text>
                <text
                  x={centerX}
                  y={46}
                  textAnchor="middle"
                  fontSize="10"
                  fill="var(--color-text-secondary)"
                >
                  <title>{rawSub}</title>
                  {truncateLabel(rawSub, 24)}
                </text>
              </g>
            );
          })}

          {/* 2. 左侧血缘步骤导引线（将步骤行视觉锚定到左侧血缘轨道） */}
          {showLineage &&
            arcs.length > 0 &&
            steps.map((step, idx) => {
              if (!involvedRows.has(idx)) return null;
              const fromX = participantXMap.get(step.from_participant) ?? (participantStartX + colWidth / 2);
              const toX = participantXMap.get(step.to_participant) ?? (participantStartX + 1.5 * colWidth);
              const targetX = Math.min(fromX, toX) - 6;
              const y = stepRowYList[idx];
              const isEndpointHighlighted =
                highlightedArc &&
                (highlightedArc.group.fromRow === idx || highlightedArc.group.toRow === idx);

              return (
                <line
                  key={`anchor-guide-${step.step_index}`}
                  x1={anchorX + 12}
                  y1={y}
                  x2={targetX}
                  y2={y}
                  stroke={isEndpointHighlighted ? highlightedArc.color : 'var(--color-border-primary)'}
                  strokeWidth={isEndpointHighlighted ? '1.4' : '1'}
                  strokeDasharray="2 3"
                  opacity={highlightedKey && !isEndpointHighlighted ? 0.25 : 0.7}
                />
              );
            })}

          {/* 3. 交互步连线与三段耗时色柱 */}
          {steps.map((step, idx) => {
            const isSelected = selectedStepIndex === step.step_index;
            const fromX = participantXMap.get(step.from_participant) ?? (participantStartX + colWidth / 2);
            const toX = participantXMap.get(step.to_participant) ?? (participantStartX + 1.5 * colWidth);
            const y = stepRowYList[idx];
            const isSelfCall = Math.abs(fromX - toX) < 1;

            const isEventStep = step.step_kind === 'CONTRACT_EVENT' && Boolean(step.event);
            const isReqErr =
              !isEventStep &&
              ((step.record.status_code !== '0' && step.record.status_code !== 0) ||
                step.record.biz_error);
            const isMockMiss = step.replay_overlay?.status === 'MOCK_MISS';
            const isScopedHit = step.replay_overlay?.status === 'SCOPED_HIT';
            const hasDiff = step.replay_overlay && (step.replay_overlay.diff_count ?? 0) > 0;

            let arrowColor = isEventStep ? 'var(--color-accent, #8b5cf6)' : 'var(--color-primary)';
            let markerId = isEventStep ? 'url(#arrow-event)' : 'url(#arrow-solid)';
            if (isMockMiss || isReqErr || (isEventStep && step.replay_overlay?.status === 'FAILED')) {
              arrowColor = 'var(--color-danger)';
              markerId = 'url(#arrow-error)';
            }

            const corrEntries = isEventStep && step.event?.correlation ? Object.entries(step.event.correlation) : [];
            const corrSummary = corrEntries.map(([k, v]) => `${k}=${String(v)}`).join(', ');
            const eventWindowBadge = isEventStep ? formatEventWindowBadge(step.event) : null;
            const stepLabelText = isEventStep
              ? `S${step.step_index} ⚡ PUB ${step.event?.topic || step.record.operation}${corrSummary ? ` (${corrSummary})` : ''}`
              : `S${step.step_index} ${step.record.operation} (${step.duration_us}µs)`;
            const stepTooltip = isEventStep
              ? `${stepLabelText}${step.event?.id ? ` · 事件 ID:${step.event.id}` : ''}${eventWindowBadge?.title ? ` · ${eventWindowBadge.title}` : ''}`
              : `${stepLabelText}${step.record.seq_no && step.record.seq_no > 0 ? ` · 捕获序 #${step.record.seq_no}` : ''}${step.record.id ? ` · ID:${step.record.id}` : ''}`;

            const midX = (fromX + toX) / 2;
            const selfLoopWidth = 42;
            const selfLoopHalfH = 14;
            const selfPathD = `M ${fromX} ${y - selfLoopHalfH} C ${fromX + selfLoopWidth} ${y - selfLoopHalfH}, ${fromX + selfLoopWidth} ${y + selfLoopHalfH}, ${fromX + 6} ${y + selfLoopHalfH}`;

            return (
              <g
                key={step.step_index}
                className={`code-seq-step-group ${isSelected ? 'selected' : ''}`}
                onClick={() => onSelectStep(step)}
                style={{ cursor: 'pointer' }}
                data-testid={`sequence-step-${step.step_index}`}
              >
                <title>{stepTooltip}</title>
                {isSelected && (
                  <rect
                    x={isSelfCall ? fromX - 16 : Math.min(fromX, toX) - 20}
                    y={y - 25}
                    width={isSelfCall ? selfLoopWidth + 160 : Math.abs(toX - fromX) + 40}
                    height={50}
                    rx={6}
                    fill="var(--color-primary-subtle)"
                    stroke="var(--color-primary)"
                    strokeWidth="1"
                    strokeDasharray="2 2"
                  />
                )}

                {isSelfCall ? (
                  <path
                    d={selfPathD}
                    fill="none"
                    stroke={arrowColor}
                    strokeWidth={isSelected ? '2.5' : '1.8'}
                    strokeDasharray={isEventStep ? '6 3' : undefined}
                    markerEnd={markerId}
                  />
                ) : (
                  <line
                    x1={fromX}
                    y1={y}
                    x2={toX > fromX ? toX - 6 : toX + 6}
                    y2={y}
                    stroke={arrowColor}
                    strokeWidth={isSelected ? '2.5' : '1.8'}
                    strokeDasharray={isEventStep ? '6 3' : undefined}
                    markerEnd={markerId}
                  />
                )}

                <text
                  x={isSelfCall ? fromX + selfLoopWidth + 6 : midX}
                  y={isSelfCall ? y - 2 : y - 8}
                  textAnchor={isSelfCall ? 'start' : 'middle'}
                  fontSize="11"
                  fontWeight="600"
                  fill={arrowColor}
                >
                  {stepLabelText}
                </text>

                {eventWindowBadge && (
                  <text
                    x={isSelfCall ? fromX + selfLoopWidth + 6 : midX}
                    y={y + 14}
                    textAnchor={isSelfCall ? 'start' : 'middle'}
                    fontSize="10"
                    fontWeight={eventWindowBadge.isWarning ? '600' : '500'}
                    fill={eventWindowBadge.isWarning ? 'var(--color-warning)' : 'var(--color-text-secondary)'}
                    data-testid={`sequence-step-window-badge-${step.step_index}`}
                  >
                    {`[${eventWindowBadge.text}]`}
                  </text>
                )}

                {step.replay_overlay && (
                  <text
                    x={isSelfCall ? fromX + selfLoopWidth + 6 : midX}
                    y={eventWindowBadge ? y + 28 : y + 16}
                    textAnchor={isSelfCall ? 'start' : 'middle'}
                    fontSize="10"
                    fontWeight="600"
                    fill={isMockMiss || hasDiff ? 'var(--color-danger)' : 'var(--color-success)'}
                  >
                    {isMockMiss && '[⚠️ MOCK_MISS 阻断]'}
                    {isScopedHit && '[✅ SCOPED_HIT 精确匹配]'}
                    {hasDiff && `[⚠️ RSP_DIFF ${step.replay_overlay.diff_count}处差异]`}
                    {!isMockMiss && !isScopedHit && !hasDiff && `[重放: ${step.replay_overlay.status}]`}
                  </text>
                )}

                {step.stage_timing && (
                  <g className="code-seq-stage-timing-pillar">
                    <rect
                      x={toX - 4}
                      y={y - 12}
                      width={8}
                      height={24}
                      rx={2}
                      fill="var(--color-primary)"
                    >
                      <title>{`执行耗时: ${step.stage_timing.server_exec_us ?? 0}µs`}</title>
                    </rect>
                  </g>
                )}
              </g>
            );
          })}

          {/* 4. 参数传递血缘贝塞尔曲线层（先画全部弧线，再画胶囊与锚点避免线穿字） */}
          {showLineage &&
            arcs.map((arc) => {
              const isHighlighted = highlightedKey === arc.group.groupKey;
              const isDimmed = Boolean(highlightedKey && !isHighlighted);
              const pathD = `M ${arc.anchorX - 10} ${arc.y1} C ${arc.ctrlX} ${arc.y1}, ${arc.ctrlX} ${arc.y2}, ${arc.anchorX - 11} ${arc.y2}`;

              return (
                <g
                  key={`lineage-arc-${arc.group.groupKey}`}
                  className="code-seq-lineage-arc"
                  opacity={isDimmed ? 0.25 : 1}
                  onMouseEnter={() => setHoveredGroupKey(arc.group.groupKey)}
                  onMouseLeave={() => setHoveredGroupKey(null)}
                  onClick={() => handleArcClick(arc.group.groupKey)}
                  style={{ cursor: 'pointer' }}
                  data-testid={`lineage-arc-${arc.group.groupKey}`}
                >
                  <title>{arc.group.tooltip}</title>
                  <path
                    d={pathD}
                    fill="none"
                    stroke={arc.color}
                    strokeWidth={isHighlighted ? '2.4' : '1.7'}
                    strokeDasharray={arc.group.direction === 'down' ? '5 3' : '3 3'}
                    markerEnd={arc.markerEnd}
                  />
                </g>
              );
            })}

          {/* 5. 血缘步骤锚点徽章（#1, #2...） */}
          {showLineage &&
            arcs.length > 0 &&
            steps.map((step, idx) => {
              if (!involvedRows.has(idx)) return null;
              const y = stepRowYList[idx];
              const isEndpointHighlighted =
                highlightedArc &&
                (highlightedArc.group.fromRow === idx || highlightedArc.group.toRow === idx);

              return (
                <g key={`anchor-badge-${step.step_index}`} className="code-seq-lineage-anchor">
                  <rect
                    x={anchorX - 10}
                    y={y - 9}
                    width={22}
                    height={18}
                    rx={9}
                    fill={
                      isEndpointHighlighted
                        ? 'var(--color-primary-subtle)'
                        : 'var(--color-bg-elevated)'
                    }
                    stroke={
                      isEndpointHighlighted ? 'var(--color-primary)' : 'var(--color-border-primary)'
                    }
                    strokeWidth="1.2"
                  />
                  <text
                    x={anchorX + 1}
                    y={y + 3.5}
                    textAnchor="middle"
                    fontSize="10"
                    fontWeight="600"
                    fontFamily="var(--font-family-mono)"
                    fill="var(--color-text-primary)"
                  >
                    S{step.step_index}
                  </text>
                </g>
              );
            })}

          {/* 6. 血缘胶囊标签层（顶层绘制，纯语义 Token，无重叠无裁切） */}
          {showLineage &&
            arcs.map((arc) => {
              const isHighlighted = highlightedKey === arc.group.groupKey;
              const isDimmed = Boolean(highlightedKey && !isHighlighted);

              return (
                <g
                  key={`lineage-pill-${arc.group.groupKey}`}
                  className="code-seq-lineage-pill"
                  opacity={isDimmed ? 0.25 : 1}
                  onMouseEnter={() => setHoveredGroupKey(arc.group.groupKey)}
                  onMouseLeave={() => setHoveredGroupKey(null)}
                  onClick={() => handleArcClick(arc.group.groupKey)}
                  style={{ cursor: 'pointer' }}
                  data-testid={`lineage-pill-${arc.group.groupKey}`}
                >
                  <title>{arc.group.tooltip}</title>
                  <rect
                    x={arc.pillX}
                    y={arc.pillY}
                    width={arc.pillWidth}
                    height={arc.pillHeight}
                    rx={10}
                    fill="var(--color-bg-surface)"
                    stroke={arc.color}
                    strokeWidth={isHighlighted ? '1.8' : '1.2'}
                  />
                  <text
                    x={arc.pillX + 8}
                    y={arc.pillY + 13.5}
                    fontSize="11"
                    fontWeight="700"
                    fill={arc.color}
                  >
                    {arc.group.direction === 'down' ? '↓' : '↑'}
                  </text>
                  <text
                    x={arc.pillX + 19}
                    y={arc.pillY + 13.5}
                    fontSize="11"
                    fontWeight="500"
                    fontFamily="var(--font-family-mono)"
                    fill="var(--color-text-primary)"
                  >
                    {arc.group.pillText}
                  </text>
                </g>
              );
            })}
        </svg>
      </div>

      {/* 内联血缘参数流转明细面板（常规文档流，按需展开） */}
      {showLineage && detailOpen && detailGroups.length > 0 && (
        <div
          className="code-sequence-lineage-detail-panel"
          data-testid="sequence-lineage-detail-panel"
        >
          <div className="code-sequence-lineage-detail-header">
            <span className="code-sequence-lineage-detail-title">
              {activeGroupKey
                ? `参数传递血缘明细 · 步骤 S${detailGroups[0].fromStepIndex} (${detailGroups[0].fromOperation}) ➔ S${detailGroups[0].toStepIndex} (${detailGroups[0].toOperation}) · 共 ${detailGroups[0].items.length} 项`
                : `全链路参数传递血缘明细 · 共 ${arcGroups.length} 组 / ${effectiveEdgeCount} 项`}
            </span>
            <div className="code-sequence-lineage-detail-actions">
              {activeGroupKey && (
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--xs"
                  onClick={() => setActiveGroupKey(null)}
                >
                  查看全部 ({arcGroups.length}组)
                </button>
              )}
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                onClick={() => {
                  setDetailOpen(false);
                  setActiveGroupKey(null);
                }}
              >
                收起
              </button>
            </div>
          </div>

          <div className="code-sequence-lineage-detail-body">
            {detailGroups.map((group) => (
              <div key={group.groupKey} className="code-sequence-lineage-group-block">
                <div className="code-sequence-lineage-group-heading">
                  <span
                    className={`code-sequence-lineage-dir-badge code-sequence-lineage-dir-badge--${group.direction}`}
                  >
                    {group.direction === 'down' ? '↓ 向下传递' : '↑ 结果回流'}
                  </span>
                  <span>
                    S{group.fromStepIndex} {group.fromOperation} ➔ S{group.toStepIndex}{' '}
                    {group.toOperation}
                  </span>
                  <span className="code-sequence-lineage-group-count">
                    ({group.items.length} 项)
                  </span>
                </div>
                <div className="code-sequence-lineage-items-grid">
                  {group.items.map((item, idx) => (
                    <div
                      key={`${group.groupKey}-${idx}`}
                      className="code-sequence-lineage-item-row"
                    >
                      <span className="code-sequence-lineage-path">
                        S{group.fromStepIndex} {item.from_field_path}
                      </span>
                      <span className="code-sequence-lineage-arrow">➔</span>
                      <span className="code-sequence-lineage-path">
                        S{group.toStepIndex} {item.to_field_path}
                      </span>
                      <span className="code-sequence-lineage-val" title={item.sample_value}>
                        = {item.sample_value}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
};
