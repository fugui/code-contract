import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  BookOpen,
  ChevronDown,
  ChevronRight,
  FileCode2,
  FileWarning,
  Folder,
  FolderGit2,
  FolderOpen,
  FolderTree,
  Package,
  Search,
  SlidersHorizontal,
} from 'lucide-react';
import { EmptyState } from '@code/common';
import { getProtoDocsTree, getProtoServiceDocDetail } from '../../api/schema';
import { useProductContext } from '../../context/ProductContext';
import { useToast } from '../../utils/toast';
import type {
  ProtoDocTreeNodeDTO,
  ProtoDocTreeResponse,
  ProtoServiceDocDetailDTO,
} from '../../types';
import {
  buildDocPackageTree,
  buildDocSubsystemTree,
  findAncestorKeysForService,
  type DocPackageBranch,
  type DocServiceLeaf,
  type DocSubsystemBranch,
  type DocTreeViewMode,
} from './docTreeBuilder';
import {
  buildDocTreeClientCacheKey,
  buildServiceDetailClientCacheKey,
  getCachedDocTree,
  getCachedServiceDetail,
  setCachedDocTree,
  setCachedServiceDetail,
} from './docClientCache';
import { ServiceReferenceDocView } from './ServiceReferenceDocView';
import './ProtoDocsAndCodeViewer.css';

export const AUTO_COLLAPSE_SERVICE_THRESHOLD = 80;

export interface LivingProtoDocsPaneProps {
  initialTree?: ProtoDocTreeResponse;
  initialDetail?: ProtoServiceDocDetailDTO | null;
  initialServiceName?: string;
  initialSchemaId?: number | string;
  initialSearch?: string;
  initialViewMode?: DocTreeViewMode;
  onJumpToSource: (schemaId: number, filePath: string, line: number) => void;
}

function findFirstServiceBySchemaId(
  nodes: ProtoDocTreeNodeDTO[],
  targetSchemaId: number
): { serviceName: string; schemaId?: number } | null {
  for (const n of nodes) {
    if (n.node_type === 'SERVICE' && n.service_name && n.schema_id === targetSchemaId) {
      return { serviceName: n.service_name, schemaId: n.schema_id };
    }
    if (n.children && n.children.length > 0) {
      const hit = findFirstServiceBySchemaId(n.children, targetSchemaId);
      if (hit) return hit;
    }
  }
  return null;
}

export function findFirstService(
  nodes: ProtoDocTreeNodeDTO[],
  preferredSchemaId?: number | string
): { serviceName: string; schemaId?: number } | null {
  const parsedSchemaId =
    preferredSchemaId !== undefined && preferredSchemaId !== ''
      ? Number(preferredSchemaId)
      : NaN;
  if (Number.isInteger(parsedSchemaId) && parsedSchemaId > 0) {
    const preferred = findFirstServiceBySchemaId(nodes, parsedSchemaId);
    if (preferred) return preferred;
  }

  for (const n of nodes) {
    if (n.node_type === 'SERVICE' && n.service_name) {
      return { serviceName: n.service_name, schemaId: n.schema_id };
    }
    if (n.children && n.children.length > 0) {
      const hit = findFirstService(n.children);
      if (hit) return hit;
    }
  }
  return null;
}

export function shouldShowTreeLoadingPlaceholder(
  loadingTree: boolean,
  tree: ProtoDocTreeResponse | null
): boolean {
  return loadingTree && !tree;
}

function normalizeInitialServiceQuery(rawSearch: string): string {
  const trimmed = rawSearch.trim();
  if (!trimmed) return '';
  if (trimmed.includes('/')) {
    return trimmed.split('/')[0];
  }
  return trimmed;
}

function isAbortError(err: unknown): boolean {
  return Boolean(err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError');
}

function findPackageKeyForService(
  packageBranches: DocPackageBranch[],
  serviceName: string,
  schemaId?: number | string
): string | null {
  const targetSvc = serviceName.trim();
  if (!targetSvc) return null;
  const targetSchemaId =
    schemaId !== undefined && schemaId !== '' && Number.isFinite(Number(schemaId))
      ? Number(schemaId)
      : undefined;

  for (const pkg of packageBranches) {
    const hit = pkg.services.find(
      (s) =>
        s.serviceName === targetSvc &&
        (targetSchemaId === undefined || s.schemaId === targetSchemaId)
    );
    if (hit) return pkg.key;
  }
  if (targetSchemaId !== undefined) {
    return findPackageKeyForService(packageBranches, targetSvc, undefined);
  }
  return null;
}

export function computeDefaultExpandedKeys(params: {
  viewMode: DocTreeViewMode;
  subsystems: DocSubsystemBranch[];
  packageBranches: DocPackageBranch[];
  selectedService: string;
  selectedSchemaId?: number | string;
}): Set<string> {
  const expanded = new Set<string>();
  const { viewMode, subsystems, packageBranches, selectedService, selectedSchemaId } = params;

  if (viewMode === 'subsystem') {
    if (subsystems.length === 0) return expanded;
    const ancestorKeys = findAncestorKeysForService(subsystems, selectedService, selectedSchemaId);
    if (ancestorKeys.length > 0) {
      for (const k of ancestorKeys) expanded.add(k);
      return expanded;
    }
    const firstSub = subsystems[0];
    expanded.add(firstSub.key);
    const firstSchema = firstSub.schemas[0];
    if (firstSchema) {
      expanded.add(firstSchema.key);
      if (firstSchema.directServices === null && firstSchema.packages[0]) {
        expanded.add(firstSchema.packages[0].key);
      }
    }
    return expanded;
  }

  if (packageBranches.length === 0) return expanded;
  const matchedPkgKey = findPackageKeyForService(packageBranches, selectedService, selectedSchemaId);
  expanded.add(matchedPkgKey || packageBranches[0].key);
  return expanded;
}

export const LivingProtoDocsPane: React.FC<LivingProtoDocsPaneProps> = ({
  initialTree,
  initialDetail,
  initialServiceName = '',
  initialSchemaId = '',
  initialSearch = '',
  initialViewMode = 'subsystem',
  onJumpToSource,
}) => {
  const toast = useToast();
  const { activeProductId } = useProductContext();
  const prevProductIdRef = useRef<number | null>(activeProductId);
  const [searchInput, setSearchInput] = useState(() => normalizeInitialServiceQuery(initialSearch));
  const [debouncedSearch, setDebouncedSearch] = useState(() =>
    normalizeInitialServiceQuery(initialSearch)
  );
  const [categoryFilter, setCategoryFilter] = useState('');
  const [includeDeprecated, setIncludeDeprecated] = useState(true);
  const [viewMode, setViewMode] = useState<DocTreeViewMode>(initialViewMode);
  const [nodeToggleOverrides, setNodeToggleOverrides] = useState<Map<string, boolean>>(
    () => new Map()
  );

  const [tree, setTree] = useState<ProtoDocTreeResponse | null>(() => {
    if (initialTree) return initialTree;
    if (normalizeInitialServiceQuery(initialSearch)) return null;
    return getCachedDocTree(
      buildDocTreeClientCacheKey({ category: '', includeDeprecated: true })
    );
  });
  const [loadingTree, setLoadingTree] = useState(false);

  const [selectedService, setSelectedService] = useState<string>(
    initialServiceName || initialDetail?.service_name || ''
  );
  const [selectedSchemaId, setSelectedSchemaId] = useState<number | string>(
    initialSchemaId || initialDetail?.schema_id || ''
  );
  const [detail, setDetail] = useState<ProtoServiceDocDetailDTO | null>(() => {
    if (initialDetail) return initialDetail;
    const svc = initialServiceName || '';
    if (!svc) return null;
    return getCachedServiceDetail(buildServiceDetailClientCacheKey(svc, initialSchemaId));
  });
  const [loadingDetail, setLoadingDetail] = useState(false);
  const detailRef = useRef<HTMLElement | null>(null);
  const toastRef = useRef(toast);
  toastRef.current = toast;
  const selectedServiceRef = useRef<string>(selectedService);
  selectedServiceRef.current = selectedService;
  const selectedSchemaIdRef = useRef<number | string>(selectedSchemaId);
  selectedSchemaIdRef.current = selectedSchemaId;
  const isComposingRef = useRef(false);

  // 搜索防抖（清空立即生效，非空延迟 350ms，IME 组合输入期间不触发）
  useEffect(() => {
    if (isComposingRef.current) {
      return;
    }
    const trimmed = searchInput.trim();
    if (!trimmed) {
      setDebouncedSearch('');
      return;
    }
    const timer = setTimeout(() => {
      setDebouncedSearch(trimmed);
    }, 350);
    return () => {
      clearTimeout(timer);
    };
  }, [searchInput]);

  useEffect(() => {
    setNodeToggleOverrides(new Map());
  }, [debouncedSearch]);

  useEffect(() => {
    if (initialTree || typeof getProtoDocsTree !== 'function') return;
    const controller = new AbortController();
    let cancelled = false;

    const cacheKey = buildDocTreeClientCacheKey({
      category: categoryFilter || undefined,
      includeDeprecated,
      productId: activeProductId,
    });
    const cachedTree = !debouncedSearch ? getCachedDocTree(cacheKey) : null;
    if (cachedTree) {
      setTree(cachedTree);
    } else {
      setLoadingTree(true);
    }

    const fetchTree = async () => {
      try {
        const data = await getProtoDocsTree(
          {
            category: categoryFilter || undefined,
            include_deprecated: includeDeprecated,
            include_methods: false,
            search: debouncedSearch || undefined,
          },
          { signal: controller.signal }
        );
        if (cancelled) return;
        setTree(data);
        if (!debouncedSearch) {
          setCachedDocTree(cacheKey, data);
        }

        if (!selectedServiceRef.current) {
          const preferredSchemaId = selectedSchemaIdRef.current;
          const parsedPreferredId =
            preferredSchemaId !== undefined && preferredSchemaId !== ''
              ? Number(preferredSchemaId)
              : NaN;
          let first = findFirstService(data.items, preferredSchemaId);

          if (
            Number.isInteger(parsedPreferredId) &&
            parsedPreferredId > 0 &&
            first?.schemaId !== parsedPreferredId
          ) {
            const scopedData = await getProtoDocsTree(
              {
                schema_id: parsedPreferredId,
                include_deprecated: includeDeprecated,
                include_methods: false,
              },
              { signal: controller.signal }
            );
            if (cancelled) return;
            const scopedFirst = findFirstService(scopedData.items, parsedPreferredId);
            if (scopedFirst) {
              first = scopedFirst;
            }
          }

          if (!cancelled && first && !selectedServiceRef.current) {
            setSelectedService(first.serviceName);
            if (first.schemaId !== undefined) {
              setSelectedSchemaId(first.schemaId);
            }
          }
        }
      } catch (err) {
        if (cancelled || isAbortError(err)) return;
        toastRef.current.error(err instanceof Error ? err.message : '加载接口文档目录失败');
      } finally {
        if (!cancelled) setLoadingTree(false);
      }
    };

    void fetchTree();
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [initialTree, categoryFilter, includeDeprecated, debouncedSearch, activeProductId]);

  useEffect(() => {
    if (prevProductIdRef.current !== null && activeProductId !== null && prevProductIdRef.current !== activeProductId) {
      setSelectedService('');
      setSelectedSchemaId('');
      setDetail(null);
      setTree(null);
    }
    prevProductIdRef.current = activeProductId;
  }, [activeProductId]);

  useEffect(() => {
    if (initialDetail && initialDetail.service_name === selectedService) {
      return;
    }
    if (!selectedService || typeof getProtoServiceDocDetail !== 'function') {
      return;
    }
    const controller = new AbortController();
    let cancelled = false;
    const cacheKey = buildServiceDetailClientCacheKey(
      selectedService,
      selectedSchemaId,
      activeProductId
    );
    const cachedDetail = getCachedServiceDetail(cacheKey);
    if (cachedDetail) {
      setDetail(cachedDetail);
      setLoadingDetail(false);
    } else {
      setLoadingDetail(true);
    }

    getProtoServiceDocDetail(selectedService, selectedSchemaId || undefined, {
      signal: controller.signal,
    })
      .then((res) => {
        if (!cancelled && res) {
          setCachedServiceDetail(cacheKey, res);
          setDetail(res);
        }
      })
      .catch((err) => {
        if (!cancelled && !isAbortError(err)) {
          toastRef.current.error(err instanceof Error ? err.message : '加载服务接口详情失败');
        }
      })
      .finally(() => {
        if (!cancelled) setLoadingDetail(false);
      });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [initialDetail, selectedSchemaId, selectedService, activeProductId]);

  const subsystems = useMemo(
    () => (viewMode === 'subsystem' ? buildDocSubsystemTree(tree?.items ?? []) : []),
    [tree, viewMode]
  );
  const packageBranches = useMemo(
    () => (viewMode === 'package' ? buildDocPackageTree(tree?.items ?? []) : []),
    [tree, viewMode]
  );

  const isLargeTree = (tree?.total_services ?? 0) > AUTO_COLLAPSE_SERVICE_THRESHOLD;
  const defaultExpandedKeys = useMemo(() => {
    if (!isLargeTree) return new Set<string>();
    return computeDefaultExpandedKeys({
      viewMode,
      subsystems,
      packageBranches,
      selectedService,
      selectedSchemaId,
    });
  }, [isLargeTree, viewMode, subsystems, packageBranches, selectedService, selectedSchemaId]);

  // 选中服务或深链跳转时，清除目标分支上的显式折叠覆盖，保证自动展开所在分支
  useEffect(() => {
    if (!selectedService) return;
    const keysToEnsureOpen =
      viewMode === 'subsystem'
        ? findAncestorKeysForService(subsystems, selectedService, selectedSchemaId)
        : (() => {
            const pkgKey = findPackageKeyForService(
              packageBranches,
              selectedService,
              selectedSchemaId
            );
            return pkgKey ? [pkgKey] : [];
          })();
    if (keysToEnsureOpen.length === 0) return;

    setNodeToggleOverrides((prev) => {
      let changed = false;
      for (const k of keysToEnsureOpen) {
        if (prev.get(k) === false) {
          changed = true;
          break;
        }
      }
      if (!changed) return prev;
      const next = new Map(prev);
      for (const k of keysToEnsureOpen) {
        if (next.get(k) === false) {
          next.delete(k);
        }
      }
      return next;
    });
  }, [viewMode, subsystems, packageBranches, selectedService, selectedSchemaId]);

  const handleSelectService = (svcName: string, schemaId?: number) => {
    const isChanged = svcName !== selectedService || (schemaId ?? '') !== selectedSchemaId;
    setSelectedService(svcName);
    setSelectedSchemaId(schemaId ?? '');
    if (isChanged && typeof detailRef.current?.scrollIntoView === 'function') {
      detailRef.current.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  };

  const hasSearch = debouncedSearch.length > 0;

  const isNodeOpenWithOverrides = (key: string, overrides: Map<string, boolean>): boolean => {
    if (overrides.has(key)) {
      return Boolean(overrides.get(key));
    }
    if (hasSearch) return true;
    if (!isLargeTree) return true;
    return defaultExpandedKeys.has(key);
  };

  const isNodeOpen = (key: string): boolean => isNodeOpenWithOverrides(key, nodeToggleOverrides);

  const toggleNode = (key: string) => {
    setNodeToggleOverrides((prev) => {
      const next = new Map(prev);
      next.set(key, !isNodeOpenWithOverrides(key, prev));
      return next;
    });
  };

  const activeFilterCount = (categoryFilter ? 1 : 0) + (!includeDeprecated ? 1 : 0);

  const isServiceActive = (leaf: DocServiceLeaf): boolean => {
    if (selectedService !== leaf.serviceName) return false;
    if (
      selectedSchemaId !== '' &&
      selectedSchemaId !== undefined &&
      leaf.schemaId !== undefined
    ) {
      return Number(selectedSchemaId) === leaf.schemaId;
    }
    return true;
  };

  const renderServiceRow = (leaf: DocServiceLeaf, depth: number) => {
    const active = isServiceActive(leaf);
    const cls = [
      'pgit-tree-row',
      'pgit-tree-row--file',
      active ? 'pgit-tree-row--active' : '',
      leaf.isDeprecated ? 'pdoc-tree-row--deprecated' : '',
    ]
      .filter(Boolean)
      .join(' ');
    const title = leaf.summary
      ? `${leaf.serviceName} — ${leaf.summary}`
      : leaf.serviceName;

    return (
      <button
        key={leaf.key}
        type="button"
        className={cls}
        style={{ paddingLeft: 10 + depth * 14 }}
        onClick={() => handleSelectService(leaf.serviceName, leaf.schemaId)}
        title={title}
      >
        <span className="pgit-tree-row__main">
          <FileCode2 size={13} />
          <span className="pgit-tree-row__label">{leaf.label}</span>
          {leaf.ownerSource === 'SUBSYSTEM_FALLBACK' && (
            <span
              className="ucat-badge ucat-badge--warning"
              data-testid={`doc-subsystem-fallback-${leaf.serviceName}`}
              title={leaf.ownerGapReason ? `归属缺口: ${leaf.ownerGapReason}` : '已归属子系统目录树，待补充模块归属'}
            >
              子系统托底 · 待补模块
            </span>
          )}
        </span>
        <span className="pgit-tree-count">{leaf.methodCount}</span>
      </button>
    );
  };

  const renderSubsystemTree = () => {
    if (subsystems.length === 0) {
      return (
        <EmptyState
          icon={<FileWarning size={28} />}
          title={searchInput.trim() ? '没有匹配的接口' : '暂无接口文档'}
          description={searchInput.trim() ? '请更换关键词或清除搜索条件。' : '请到「契约入库」查看发布进度。契约生效后，系统会自动生成接口文档。'}
        />
      );
    }

    return subsystems.map((sub) => {
      const subOpen = isNodeOpen(sub.key);
      return (
        <div key={sub.key} className="pgit-tree-branch">
          <button
            type="button"
            className="pgit-tree-row pgit-tree-row--subsystem"
            onClick={() => toggleNode(sub.key)}
            title={`${sub.label} · ${sub.serviceCount} 服务 · ${sub.methodCount} 方法`}
          >
            <span className="pgit-tree-row__main">
              {subOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
              {subOpen ? <FolderOpen size={14} /> : <Folder size={14} />}
              <span className="pgit-tree-row__label">{sub.label}</span>
            </span>
            <span className="pgit-tree-count">{sub.serviceCount}</span>
          </button>

          {subOpen &&
            sub.schemas.map((schema) => {
              const schemaOpen = isNodeOpen(schema.key);
              const schemaTitle = [
                schema.category || 'PROTO',
                schema.label,
                schema.singlePackageName,
              ]
                .filter(Boolean)
                .join(' · ');

              return (
                <div key={schema.key} className="pgit-tree-branch">
                  <button
                    type="button"
                    className="pgit-tree-row pgit-tree-row--repo"
                    style={{ paddingLeft: 24 }}
                    onClick={() => toggleNode(schema.key)}
                    title={schemaTitle}
                  >
                    <span className="pgit-tree-row__main">
                      {schemaOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                      <FolderGit2 size={13} />
                      <span className="pgit-tree-row__label">{schema.label}</span>
                    </span>
                    <span className="pgit-tree-count">{schema.serviceCount}</span>
                  </button>

                  {schemaOpen &&
                    (schema.directServices !== null
                      ? schema.directServices.map((leaf) => renderServiceRow(leaf, 2))
                      : schema.packages.map((pkg) => {
                          const pkgOpen = isNodeOpen(pkg.key);
                          return (
                            <div key={pkg.key} className="pgit-tree-branch">
                              <button
                                type="button"
                                className="pgit-tree-row pgit-tree-row--folder"
                                style={{ paddingLeft: 38 }}
                                onClick={() => toggleNode(pkg.key)}
                                title={pkg.packageName}
                              >
                                <span className="pgit-tree-row__main">
                                  {pkgOpen ? (
                                    <ChevronDown size={13} />
                                  ) : (
                                    <ChevronRight size={13} />
                                  )}
                                  <Package size={13} />
                                  <span className="pgit-tree-row__label">{pkg.packageName}</span>
                                </span>
                                <span className="pgit-tree-count">{pkg.serviceCount}</span>
                              </button>

                              {pkgOpen &&
                                pkg.services.map((leaf) => renderServiceRow(leaf, 3))}
                            </div>
                          );
                        }))}
                </div>
              );
            })}
        </div>
      );
    });
  };

  const renderPackageTree = () => {
    if (packageBranches.length === 0) {
      return (
        <EmptyState
          icon={<FileWarning size={28} />}
          title={searchInput.trim() ? '没有匹配的接口' : '暂无接口文档'}
          description={searchInput.trim() ? '请更换关键词或清除搜索条件。' : '请到「契约入库」查看发布进度。契约生效后，系统会自动生成接口文档。'}
        />
      );
    }

    return packageBranches.map((pkg) => {
      const pkgOpen = isNodeOpen(pkg.key);
      return (
        <div key={pkg.key} className="pgit-tree-branch">
          <button
            type="button"
            className="pgit-tree-row pgit-tree-row--subsystem"
            onClick={() => toggleNode(pkg.key)}
            title={`${pkg.packageName} · ${pkg.serviceCount} 服务 · ${pkg.methodCount} 方法`}
          >
            <span className="pgit-tree-row__main">
              {pkgOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
              <Package size={13} />
              <span className="pgit-tree-row__label">{pkg.packageName}</span>
            </span>
            <span className="pgit-tree-count">{pkg.serviceCount}</span>
          </button>

          {pkgOpen && pkg.services.map((leaf) => renderServiceRow(leaf, 1))}
        </div>
      );
    });
  };

  return (
    <div className="pdoc-workbench" data-testid="living-proto-docs-pane">
      <aside className="pgit-tree-panel" aria-label="活体文档服务树">
        <div className="pgit-tree-header">
          <div className="pdoc-tree-summary-bar">
            <h3 className="pdoc-tree-panel__title">
              <FolderTree size={13} />
              <span>活体接口参考目录</span>
            </h3>
            {tree && (
              <div className="pdoc-tree-summary-bar__stats">
                <span>{tree.total_services} 服务</span>
                <span>{tree.total_methods} 方法</span>
              </div>
            )}
          </div>

          <div className="pgit-search-box">
            <Search size={14} />
            <input
              type="text"
              className="pdoc-tree-search"
              placeholder="搜索服务、方法、注释、@error_code..."
              value={searchInput}
              onCompositionStart={() => {
                isComposingRef.current = true;
              }}
              onCompositionEnd={(e) => {
                isComposingRef.current = false;
                setSearchInput(e.currentTarget.value);
              }}
              onChange={(e) => setSearchInput(e.target.value)}
            />
          </div>

          <div className="pgit-tree-mode-row">
            <div className="code-tab-pills" role="group" aria-label="文档目录树视图模式">
              <button
                type="button"
                data-testid="doc-tree-mode-subsystem"
                className={`code-pill-btn ${viewMode === 'subsystem' ? 'code-pill-btn--active' : ''}`}
                onClick={() => setViewMode('subsystem')}
              >
                按子系统
              </button>
              <button
                type="button"
                data-testid="doc-tree-mode-package"
                className={`code-pill-btn ${viewMode === 'package' ? 'code-pill-btn--active' : ''}`}
                onClick={() => setViewMode('package')}
              >
                按包名
              </button>
            </div>

            <details className="pgit-filter-details">
              <summary className="pgit-filter-summary">
                <SlidersHorizontal size={12} />
                <span>筛选</span>
                {activeFilterCount > 0 && (
                  <span className="pgit-tree-count">{activeFilterCount}</span>
                )}
              </summary>
              <div className="pgit-filter-body">
                <select
                  className="code-select"
                  value={categoryFilter}
                  onChange={(e) => setCategoryFilter(e.target.value)}
                  aria-label="契约分类筛选"
                >
                  <option value="">全部分类</option>
                  <option value="BUSINESS">BUSINESS 业务契约</option>
                  <option value="GATEWAY">GATEWAY 网关契约</option>
                  <option value="BASE_LIB">BASE_LIB 公共依赖库</option>
                </select>

                <label className="pgit-check">
                  <input
                    type="checkbox"
                    checked={includeDeprecated}
                    onChange={(e) => setIncludeDeprecated(e.target.checked)}
                  />
                  <span>显示已废弃</span>
                </label>
              </div>
            </details>
          </div>
        </div>

        <div
          className={`pgit-tree-scroll${loadingTree && tree ? ' pgit-tree-scroll--refreshing' : ''}`}
          aria-busy={loadingTree || undefined}
        >
          {shouldShowTreeLoadingPlaceholder(loadingTree, tree) ? (
            <div className="pdoc-empty">正在聚合活体文档索引...</div>
          ) : viewMode === 'subsystem' ? (
            renderSubsystemTree()
          ) : (
            renderPackageTree()
          )}
        </div>
      </aside>

      <main ref={detailRef} className="pdoc-detail">
        {loadingDetail ? (
          <div className="pdoc-card pdoc-card--full-state">
            <p className="pdoc-card__subtitle">正在解码服务契约详情、Enum 字典与黄金样本...</p>
          </div>
        ) : detail ? (
          <ServiceReferenceDocView detail={detail} onJumpToSource={onJumpToSource} />
        ) : (
          <div className="pdoc-card pdoc-card--full-state">
            <EmptyState
              icon={<BookOpen size={36} />}
              title="从左侧选择服务，查看接口文档"
              description="支持 @owner、@deprecated、@error_code、AST 缺省示例、ACTIVE 黄金样本与离线 Markdown 一键导出。"
            />
          </div>
        )}
      </main>
    </div>
  );
};
