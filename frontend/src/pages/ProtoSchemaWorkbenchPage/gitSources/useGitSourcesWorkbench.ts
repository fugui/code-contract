import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import * as schemaApi from '../../../api/schema';
import { subscribeServerEvents } from '../../../api/sse';
import { useToast } from '../../../utils/toast';
import type {
  GitProtoBundleDTO,
  GitRepoDTO,
  GitSyncCompletedEventPayload,
  ProtoFileContentResponse,
  ProtoFileDTO,
  ProtoFilesTreeResponse,
} from '../../../types';
import {
  buildCleanSubsystemTree,
  buildFallbackSubsystemTree,
  resolveCleanRelativePath,
} from '../cleanTreeBuilder';
import type { GitSourcesWorkbenchPaneProps, TreeViewMode } from '../GitSourcesWorkbenchPane';

export interface AutoRevealTarget {
  revealKey: string;
  subsystemSlug: string;
  repoId: number;
  needsLazyLoad: boolean;
}

function parseHashLine(hash: string): number {
  const matched = /^#L(\d+)$/i.exec(hash.trim());
  if (!matched) return 1;
  const parsed = Number(matched[1]);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 1;
}

function parsePositiveParam(raw: string | null): number | null {
  if (!raw) return null;
  const num = Number(raw);
  return Number.isFinite(num) && num > 0 ? num : null;
}

function findFileInTree(tree: ProtoFilesTreeResponse | null, fileId: number | null): ProtoFileDTO | null {
  if (!tree || !fileId) return null;
  for (const grp of tree.groups) {
    const hit = grp.files.find((f) => f.id === fileId);
    if (hit) return hit;
  }
  return null;
}

function mergeSubsystemGroupFiles(
  prev: ProtoFilesTreeResponse | null,
  next: ProtoFilesTreeResponse,
  preferHydratedFromNext: boolean
): ProtoFilesTreeResponse {
  if (!prev || prev.view !== next.view) {
    return next;
  }
  if (prev.view === 'subsystem' && next.view === 'subsystem') {
    const prevMap = new Map<number, ProtoFileDTO[]>();
    for (const g of prev.groups) {
      if (g.files.length > 0) prevMap.set(g.git_repo_id, g.files);
    }
    return {
      ...next,
      groups: next.groups.map((g) => {
        if (preferHydratedFromNext && g.files.length > 0) return g;
        const cached = prevMap.get(g.git_repo_id);
        return g.files.length === 0 && cached && cached.length > 0 ? { ...g, files: cached } : g;
      }),
    };
  }
  if (prev.view === 'package' && next.view === 'package') {
    const prevMap = new Map<string, ProtoFileDTO[]>();
    for (const g of prev.groups) {
      if (g.files.length > 0) prevMap.set(g.package_name, g.files);
    }
    return {
      ...next,
      groups: next.groups.map((g) => {
        if (preferHydratedFromNext && g.files.length > 0) return g;
        const cached = prevMap.get(g.package_name);
        return g.files.length === 0 && cached && cached.length > 0 ? { ...g, files: cached } : g;
      }),
    };
  }
  return next;
}

export function resolveAutoRevealTarget(
  fileId: number | undefined,
  repoId: number | undefined,
  treeData: ProtoFilesTreeResponse | null,
  lastRevealedKey: string | null,
  loadingRepoId: number | null
): AutoRevealTarget | null {
  if (!fileId || !repoId || !treeData || treeData.view !== 'subsystem') {
    return null;
  }
  const revealKey = `${fileId}:${repoId}`;
  if (lastRevealedKey === revealKey) {
    return null;
  }
  const grp = treeData.groups.find((g) => g.git_repo_id === repoId);
  if (!grp) {
    return null;
  }
  return {
    revealKey,
    subsystemSlug: (grp.subsystem_slug || '').trim() || '_unassigned',
    repoId,
    needsLazyLoad: grp.files.length === 0 && (grp.total_count ?? 0) > 0 && loadingRepoId !== repoId,
  };
}

export function useGitSourcesWorkbench(props: GitSourcesWorkbenchPaneProps) {
  const {
    isAdmin = false,
    readOnlyConsumer = false,
    initialSchemaName = '',
    initialFileId,
    initialHighlightLine,
    initialGitRepos,
    initialSelectedRepoId,
    initialSelectedBundleId,
    initialFiles,
    initialSelectedFileId,
    initialContent,
    initialManageOpen = false,
    initialConsistencyOpen = false,
    initialTree,
    initialTreeViewMode = 'clean',
  } = props;

  const [searchParams, setSearchParams] = useSearchParams();
  const location = useLocation();
  const toast = useToast();

  const urlRepoId = parsePositiveParam(searchParams.get('repo_id'));
  const urlBundleId = parsePositiveParam(searchParams.get('bundle_id'));
  const urlFileId = parsePositiveParam(searchParams.get('file_id'));
  const hashLine = parseHashLine(location.hash);

  const [gitRepos, setGitRepos] = useState<GitRepoDTO[]>(initialGitRepos ?? []);
  const [reposLoading, setReposLoading] = useState<boolean>(initialGitRepos === undefined);
  const [selectedRepoId, setSelectedRepoId] = useState<number | null>(
    urlRepoId ?? initialSelectedRepoId ?? (!readOnlyConsumer ? (initialGitRepos?.[0]?.id ?? null) : null)
  );
  const [selectedBundleId, setSelectedBundleId] = useState<number | null>(
    urlBundleId ?? initialSelectedBundleId ?? null
  );

  const resolvedInitialTree = useMemo<ProtoFilesTreeResponse | null>(() => {
    if (initialTree !== undefined) return initialTree;
    if (initialFiles !== undefined) {
      return buildFallbackSubsystemTree(initialFiles, initialGitRepos ?? []);
    }
    return null;
  }, [initialTree, initialFiles, initialGitRepos]);

  const [treeViewMode, setTreeViewMode] = useState<TreeViewMode>(initialTreeViewMode);
  const [treeData, setTreeData] = useState<ProtoFilesTreeResponse | null>(resolvedInitialTree);
  const [treeLoading, setTreeLoading] = useState<boolean>(
    initialTree === undefined && initialFiles === undefined
  );
  const [loadingRepoId, setLoadingRepoId] = useState<number | null>(null);
  const [loadingPackage, setLoadingPackage] = useState<string | null>(null);

  const [filters, setFilters] = useState({
    searchText: initialSchemaName,
    closureOnly: false,
    subsystemFilter: '',
  });

  const [treeExpansion, setTreeExpansion] = useState(() => {
    const subsystems = new Set<string>();
    const repoIds = new Set<number>();
    const packages = new Set<string>();
    if (resolvedInitialTree?.view === 'subsystem') {
      for (const g of resolvedInitialTree.groups) {
        if (g.files.length > 0) {
          subsystems.add((g.subsystem_slug || '').trim() || '_unassigned');
          repoIds.add(g.git_repo_id);
        }
      }
    } else if (resolvedInitialTree?.view === 'package') {
      for (const g of resolvedInitialTree.groups) {
        if (g.files.length > 0) packages.add(g.package_name);
      }
    }
    return {
      subsystems,
      repoIds,
      collapsedFolders: new Set<string>(),
      packages,
    };
  });

  const resolvedInitialFileId =
    urlFileId ?? initialSelectedFileId ?? initialFileId ?? (initialFiles?.[0]?.id ?? null);
  const resolvedInitialLine = hashLine > 1 ? hashLine : (initialHighlightLine ?? 1);

  const [selectedFileId, setSelectedFileId] = useState<number | null>(resolvedInitialFileId);
  const [highlightLine, setHighlightLine] = useState<number>(resolvedInitialLine);
  const [contentData, setContentData] = useState<ProtoFileContentResponse | null>(initialContent ?? null);
  const [contentLoading, setContentLoading] = useState<boolean>(false);
  const [sourceStageMode, setSourceStageMode] = useState<'clean' | 'raw' | 'split'>('clean');
  const [infoExpanded, setInfoExpanded] = useState<boolean>(false);

  const [drawers, setDrawers] = useState({
    manageOpen: initialManageOpen,
    consistencyOpen: initialConsistencyOpen,
    conflictOpen: false,
  });
  const [syncDispatching, setSyncDispatching] = useState<boolean>(false);

  const skipInitialReposFetchRef = useRef<boolean>(initialGitRepos !== undefined);
  const skipInitialTreeFetchRef = useRef<boolean>(initialTree !== undefined || initialFiles !== undefined);
  const skipInitialContentFetchRef = useRef<boolean>(initialContent !== undefined);

  const selectedFileIdRef = useRef<number | null>(selectedFileId);
  selectedFileIdRef.current = selectedFileId;
  const expandedRepoIdsRef = useRef<Set<number>>(treeExpansion.repoIds);
  expandedRepoIdsRef.current = treeExpansion.repoIds;
  const expandedPackagesRef = useRef<Set<string>>(treeExpansion.packages);
  expandedPackagesRef.current = treeExpansion.packages;
  const contentFileRef = useRef<ProtoFileDTO | null>(contentData?.file ?? null);
  contentFileRef.current = contentData?.file ?? null;
  const urlFileIdRef = useRef<number | null>(urlFileId);
  urlFileIdRef.current = urlFileId;
  const loadingRepoIdRef = useRef<number | null>(loadingRepoId);
  loadingRepoIdRef.current = loadingRepoId;
  const autoRevealedFileKeyRef = useRef<string | null>(null);

  const selectedRepo = useMemo(
    () => gitRepos.find((r) => r.id === selectedRepoId) ?? null,
    [gitRepos, selectedRepoId]
  );

  const selectedBundle: GitProtoBundleDTO | null = useMemo(() => {
    if (!selectedRepo || !selectedBundleId) return null;
    return selectedRepo.bundles?.find((b) => b.id === selectedBundleId) ?? null;
  }, [selectedRepo, selectedBundleId]);

  const activeFileMeta = useMemo<ProtoFileDTO | null>(() => {
    return (
      contentData?.file ??
      findFileInTree(treeData, selectedFileId) ??
      initialFiles?.find((f) => f.id === selectedFileId) ??
      null
    );
  }, [contentData?.file, treeData, selectedFileId, initialFiles]);

  const activeRepo = useMemo(
    () => gitRepos.find((r) => r.id === activeFileMeta?.git_repo_id) ?? selectedRepo,
    [gitRepos, activeFileMeta?.git_repo_id, selectedRepo]
  );

  const normalizedViolations = useMemo(
    () =>
      (contentData?.violations ?? []).map((v) => ({
        ...v,
        line: v.line && v.line > 0 ? v.line : (v.file_line ?? 1),
      })),
    [contentData?.violations]
  );

  const prevUrlFileIdRef = useRef<number | null>(urlFileId);
  useEffect(() => {
    if (urlFileId && urlFileId !== prevUrlFileIdRef.current) {
      prevUrlFileIdRef.current = urlFileId;
      skipInitialContentFetchRef.current = false;
      setSelectedFileId(urlFileId);
    }
    if (hashLine > 1 || location.hash === '#L1') {
      setHighlightLine(hashLine);
    }
  }, [urlFileId, hashLine, location.hash]);

  const loadGitRepos = useCallback(async () => {
    setReposLoading(true);
    try {
      const resp = await schemaApi.listGitRepos({
        proto_status: 'HAS_PROTO',
        sync_enabled: true,
        service_group: !readOnlyConsumer ? filters.subsystemFilter || undefined : undefined,
        page: 1,
        page_size: 100,
      });
      const items = resp.items ?? [];
      setGitRepos(items);
      if (items.length > 0 && !readOnlyConsumer && selectedRepoId === null && !urlFileIdRef.current) {
        setSelectedRepoId(items[0].id);
      }
    } catch (err) {
      toast.error((err as Error).message || '加载 Git 仓库列表失败');
    } finally {
      setReposLoading(false);
    }
  }, [readOnlyConsumer, filters.subsystemFilter, selectedRepoId, toast]);

  const buildTreeQueryBase = useCallback(
    (mode: TreeViewMode) => ({
      view: (mode === 'clean' ? 'subsystem' : 'package') as 'subsystem' | 'package',
      subsystem: !readOnlyConsumer ? filters.subsystemFilter || undefined : undefined,
      git_repo_id: !readOnlyConsumer ? (selectedRepoId ?? undefined) : undefined,
      in_service_closure: filters.closureOnly ? true : undefined,
      search: filters.searchText.trim() || undefined,
    }),
    [readOnlyConsumer, filters.subsystemFilter, selectedRepoId, filters.closureOnly, filters.searchText]
  );

  const expandRepoFiles = useCallback(
    async (repoId: number) => {
      setLoadingRepoId(repoId);
      try {
        const resp = await schemaApi.getProtoFilesTree({
          ...buildTreeQueryBase('clean'),
          summary_only: true,
          expand_repo_id: repoId,
        });
        setTreeData((prev) => mergeSubsystemGroupFiles(prev, resp, true));
        if (resp.view === 'subsystem') {
          const grp = resp.groups.find((g) => g.git_repo_id === repoId);
          if (grp && grp.files.length > 0 && !selectedFileIdRef.current && !urlFileIdRef.current) {
            setSelectedFileId(grp.files[0].id);
          }
        }
      } catch (err) {
        toast.error((err as Error).message || '懒加载仓库契约文件失败');
      } finally {
        setLoadingRepoId((prev) => (prev === repoId ? null : prev));
      }
    },
    [buildTreeQueryBase, toast]
  );

  const expandPackageFiles = useCallback(
    async (pkgName: string) => {
      setLoadingPackage(pkgName);
      try {
        const resp = await schemaApi.getProtoFilesTree({
          ...buildTreeQueryBase('package'),
          summary_only: true,
          expand_package: pkgName,
        });
        setTreeData((prev) => mergeSubsystemGroupFiles(prev, resp, true));
        if (resp.view === 'package') {
          const grp = resp.groups.find((g) => g.package_name === pkgName);
          if (grp && grp.files.length > 0 && !selectedFileIdRef.current && !urlFileIdRef.current) {
            setSelectedFileId(grp.files[0].id);
          }
        }
      } catch (err) {
        toast.error((err as Error).message || '懒加载包契约文件失败');
      } finally {
        setLoadingPackage((prev) => (prev === pkgName ? null : prev));
      }
    },
    [buildTreeQueryBase, toast]
  );

  const loadTreeSummary = useCallback(
    async (mode: TreeViewMode) => {
      setTreeLoading(true);
      try {
        const hasSearch = filters.searchText.trim().length > 0;
        const resp = await schemaApi.getProtoFilesTree({
          ...buildTreeQueryBase(mode),
          summary_only: !hasSearch,
        });
        setTreeData((prev) => mergeSubsystemGroupFiles(prev, resp, false));

        if (resp.view === 'subsystem') {
          if (hasSearch) {
            const nextSubs = new Set<string>();
            const nextRepos = new Set<number>();
            let firstFile: ProtoFileDTO | null = null;
            for (const g of resp.groups) {
              if (g.files.length > 0) {
                nextSubs.add((g.subsystem_slug || '').trim() || '_unassigned');
                nextRepos.add(g.git_repo_id);
                if (!firstFile) firstFile = g.files[0];
              }
            }
            setTreeExpansion((prev) => ({ ...prev, subsystems: nextSubs, repoIds: nextRepos }));
            if (!selectedFileIdRef.current && !urlFileIdRef.current && firstFile) {
              setSelectedFileId(firstFile.id);
            }
            return;
          }
          if (resp.groups.length > 0) {
            const preferredRepoId = urlRepoId ?? initialSelectedRepoId ?? contentFileRef.current?.git_repo_id ?? null;
            const currentExpanded = expandedRepoIdsRef.current;
            const targetGrp =
              (preferredRepoId
                ? resp.groups.find((g) => g.git_repo_id === preferredRepoId && (g.total_count ?? g.files.length) > 0)
                : undefined) ??
              resp.groups.find((g) => currentExpanded.has(g.git_repo_id) && (g.total_count ?? g.files.length) > 0) ??
              resp.groups.find((g) => (g.total_count ?? g.files.length) > 0) ??
              resp.groups[0];

            if (targetGrp) {
              const targetSubSlug = (targetGrp.subsystem_slug || '').trim() || '_unassigned';
              setTreeExpansion((prev) => {
                if (prev.subsystems.has(targetSubSlug) && prev.repoIds.has(targetGrp.git_repo_id)) return prev;
                const subsystems = new Set(prev.subsystems);
                subsystems.add(targetSubSlug);
                const repoIds = new Set(prev.repoIds);
                repoIds.add(targetGrp.git_repo_id);
                return { ...prev, subsystems, repoIds };
              });
              if (targetGrp.files.length === 0 && (targetGrp.total_count ?? 0) > 0) {
                void expandRepoFiles(targetGrp.git_repo_id);
              } else if (targetGrp.files.length > 0 && !selectedFileIdRef.current && !urlFileIdRef.current) {
                setSelectedFileId(targetGrp.files[0].id);
              }
            }
          }
          return;
        }

        if (resp.view === 'package') {
          if (hasSearch) {
            const nextPkgs = new Set<string>();
            let firstFile: ProtoFileDTO | null = null;
            for (const g of resp.groups) {
              if (g.files.length > 0) {
                nextPkgs.add(g.package_name);
                if (!firstFile) firstFile = g.files[0];
              }
            }
            setTreeExpansion((prev) => ({ ...prev, packages: nextPkgs }));
            if (!selectedFileIdRef.current && !urlFileIdRef.current && firstFile) {
              setSelectedFileId(firstFile.id);
            }
            return;
          }
          if (resp.groups.length > 0) {
            const activePkg = contentFileRef.current?.package_name || '';
            const currentExpanded = expandedPackagesRef.current;
            const targetPkg =
              (activePkg
                ? resp.groups.find((g) => g.package_name === activePkg && (g.total_count ?? g.files.length) > 0)
                : undefined) ??
              resp.groups.find((g) => currentExpanded.has(g.package_name) && (g.total_count ?? g.files.length) > 0) ??
              resp.groups.find((g) => (g.total_count ?? g.files.length) > 0) ??
              resp.groups[0];

            if (targetPkg) {
              setTreeExpansion((prev) => {
                if (prev.packages.has(targetPkg.package_name)) return prev;
                const packages = new Set(prev.packages);
                packages.add(targetPkg.package_name);
                return { ...prev, packages };
              });
              if (targetPkg.files.length === 0 && (targetPkg.total_count ?? 0) > 0) {
                void expandPackageFiles(targetPkg.package_name);
              } else if (targetPkg.files.length > 0 && !selectedFileIdRef.current && !urlFileIdRef.current) {
                setSelectedFileId(targetPkg.files[0].id);
              }
            }
          }
        }
      } catch (err) {
        toast.error((err as Error).message || '加载契约目录树失败');
      } finally {
        setTreeLoading(false);
      }
    },
    [filters.searchText, buildTreeQueryBase, urlRepoId, initialSelectedRepoId, expandRepoFiles, expandPackageFiles, toast]
  );

  const loadFileDetail = useCallback(
    async (fileId: number) => {
      setContentLoading(true);
      try {
        setContentData(await schemaApi.getProtoFileContent(fileId));
      } catch (err) {
        toast.error((err as Error).message || '加载源码与版本明细失败');
      } finally {
        setContentLoading(false);
      }
    },
    [toast]
  );

  useEffect(() => {
    if (skipInitialReposFetchRef.current) {
      skipInitialReposFetchRef.current = false;
      return;
    }
    void loadGitRepos();
  }, [loadGitRepos]);

  useEffect(() => {
    if (skipInitialTreeFetchRef.current) {
      skipInitialTreeFetchRef.current = false;
      return;
    }
    void loadTreeSummary(treeViewMode);
  }, [treeViewMode, loadTreeSummary]);

  useEffect(() => {
    if (!selectedFileId) return;
    if (skipInitialContentFetchRef.current) {
      skipInitialContentFetchRef.current = false;
      return;
    }
    void loadFileDetail(selectedFileId);
  }, [selectedFileId, loadFileDetail]);

  useEffect(() => {
    const target = resolveAutoRevealTarget(
      contentData?.file?.id,
      contentData?.file?.git_repo_id,
      treeData,
      autoRevealedFileKeyRef.current,
      loadingRepoIdRef.current
    );
    if (!target) return;
    autoRevealedFileKeyRef.current = target.revealKey;
    setTreeExpansion((prev) => {
      if (prev.subsystems.has(target.subsystemSlug) && prev.repoIds.has(target.repoId)) return prev;
      const subsystems = new Set(prev.subsystems);
      subsystems.add(target.subsystemSlug);
      const repoIds = new Set(prev.repoIds);
      repoIds.add(target.repoId);
      return { ...prev, subsystems, repoIds };
    });
    if (target.needsLazyLoad) {
      void expandRepoFiles(target.repoId);
    }
  }, [contentData?.file?.id, contentData?.file?.git_repo_id, treeData, expandRepoFiles]);

  useEffect(() => {
    if (typeof window === 'undefined' || typeof fetch === 'undefined') return;
    return subscribeServerEvents({
      onMessage: (evt) => {
        if (evt.event === 'proto_sync_job.progress') {
          const job = evt.data as { status: string };
          if (job.status !== 'RUNNING') void loadGitRepos();
          return;
        }
        if (evt.event !== 'git_sync.completed') return;
        const payload = evt.data as GitSyncCompletedEventPayload | undefined;
        if (payload?.status === 'SUCCESS') {
          toast.success(
            `Git 同步完成 (${payload.repo_name || `#${payload.repo_id}`})：更新 ${payload.files_updated ?? 0} 个文件`
          );
        } else if (payload?.status === 'FAILED') {
          toast.error(`Git 同步失败：${payload.message || '未知错误'}`);
        }
        skipInitialReposFetchRef.current = false;
        skipInitialTreeFetchRef.current = false;
        skipInitialContentFetchRef.current = false;
        void loadGitRepos();
        void loadTreeSummary(treeViewMode);
        if (selectedFileId) void loadFileDetail(selectedFileId);
      },
    });
  }, [loadGitRepos, loadTreeSummary, treeViewMode, loadFileDetail, selectedFileId, toast]);

  const handleSelectRepo = (repoId: number | null) => {
    skipInitialTreeFetchRef.current = false;
    setSelectedRepoId(repoId);
    setSelectedBundleId(null);
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (!next.has('docs_view')) next.set('tab', 'sources');
      if (repoId) next.set('repo_id', String(repoId));
      else next.delete('repo_id');
      next.delete('bundle_id');
      return next;
    });
  };

  const handleSelectBundle = (bundleId: number | null) => {
    skipInitialTreeFetchRef.current = false;
    setSelectedBundleId(bundleId);
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (!next.has('docs_view')) next.set('tab', 'sources');
      if (bundleId) next.set('bundle_id', String(bundleId));
      else next.delete('bundle_id');
      return next;
    });
  };

  const handleSelectFile = (file: ProtoFileDTO) => {
    skipInitialContentFetchRef.current = false;
    setSelectedFileId(file.id);
    setHighlightLine(1);
    setSourceStageMode('clean');
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (!next.has('docs_view')) next.set('tab', 'sources');
      next.set('file_id', String(file.id));
      return next;
    });
  };

  const handleSelectLine = (line: number) => {
    setHighlightLine(line);
    if (typeof window !== 'undefined' && window.history?.replaceState) {
      const url = new URL(window.location.href);
      url.hash = `#L${line}`;
      window.history.replaceState(null, '', url.toString());
    }
  };

  const toggleSubsystem = (slug: string) => {
    setTreeExpansion((prev) => {
      const subsystems = new Set(prev.subsystems);
      if (subsystems.has(slug)) subsystems.delete(slug);
      else subsystems.add(slug);
      return { ...prev, subsystems };
    });
  };

  const toggleExpandRepoGroup = async (repoId: number, hasFilesLoaded: boolean) => {
    const nextOpen = !treeExpansion.repoIds.has(repoId);
    setTreeExpansion((prev) => {
      const repoIds = new Set(prev.repoIds);
      if (nextOpen) repoIds.add(repoId);
      else repoIds.delete(repoId);
      return { ...prev, repoIds };
    });
    if (nextOpen && !hasFilesLoaded) {
      await expandRepoFiles(repoId);
    }
  };

  const toggleFolder = (folderKey: string) => {
    setTreeExpansion((prev) => {
      const collapsedFolders = new Set(prev.collapsedFolders);
      if (collapsedFolders.has(folderKey)) collapsedFolders.delete(folderKey);
      else collapsedFolders.add(folderKey);
      return { ...prev, collapsedFolders };
    });
  };

  const toggleExpandPackageGroup = async (pkgName: string, hasFilesLoaded: boolean) => {
    const nextOpen = !treeExpansion.packages.has(pkgName);
    setTreeExpansion((prev) => {
      const packages = new Set(prev.packages);
      if (nextOpen) packages.add(pkgName);
      else packages.delete(pkgName);
      return { ...prev, packages };
    });
    if (nextOpen && !hasFilesLoaded) {
      await expandPackageFiles(pkgName);
    }
  };

  const handleTriggerSync = async (bundleOverride?: number | null) => {
    const targetRepo = activeRepo ?? selectedRepo;
    if (!targetRepo || !isAdmin) return;
    setSyncDispatching(true);
    try {
      await schemaApi.triggerGitRepoSync(targetRepo.id, {
        bundle_id: bundleOverride !== undefined ? (bundleOverride ?? undefined) : (selectedBundleId ?? undefined),
      });
      toast.info('已发起当前版本的单仓采集，整池发布后生效。');
      setGitRepos((prev) =>
        prev.map((r) => (r.id === targetRepo.id ? { ...r, last_sync_status: 'RUNNING' } : r))
      );
    } catch (err) {
      toast.error((err as Error).message || '触发同步失败');
    } finally {
      setSyncDispatching(false);
    }
  };

  const handleReNormalize = async () => {
    if (!selectedRepo || !isAdmin) return;
    setSyncDispatching(true);
    try {
      const res = await schemaApi.reNormalizeGitRepo(selectedRepo.id, true);
      toast.success(schemaApi.normalizationMessage(res));
      await loadTreeSummary(treeViewMode);
    } catch (err) {
      toast.error((err as Error).message || '离线重清洗失败');
    } finally {
      setSyncDispatching(false);
    }
  };

  const distinctSubsystems = useMemo(() => {
    const set = new Set<string>();
    for (const r of gitRepos) {
      const sg = r.service_group || r.export_target_subsystem || r.subsystem_slug;
      if (sg) set.add(sg);
    }
    return Array.from(set).sort();
  }, [gitRepos]);

  const cleanSubsystems = useMemo(() => {
    if (!treeData || treeData.view !== 'subsystem') return [];
    const groups =
      !readOnlyConsumer && selectedBundleId
        ? treeData.groups
            .map((g) => ({
              ...g,
              files: g.files.filter((f) => f.bundle_id === selectedBundleId),
            }))
            .filter((g) => g.files.length > 0 || (g.total_count ?? 0) > 0)
        : treeData.groups;
    return buildCleanSubsystemTree(groups);
  }, [treeData, readOnlyConsumer, selectedBundleId]);

  const cleanRelDisplay = activeFileMeta ? resolveCleanRelativePath(activeFileMeta) : '';

  const breadcrumbInfo = useMemo(() => {
    if (!activeFileMeta) return { dirSegments: [] as string[], fileName: '' };
    const cleanRel = resolveCleanRelativePath(activeFileMeta);
    const parts = cleanRel.split('/').filter(Boolean);
    const fileName = parts.length > 0 ? parts[parts.length - 1] : activeFileMeta.file_path;
    const dirParts = parts.slice(0, -1);

    const treeGroup =
      treeData?.view === 'subsystem'
        ? treeData.groups.find((g) => g.git_repo_id === activeFileMeta.git_repo_id)
        : undefined;
    const subSlug =
      treeGroup?.subsystem_slug ||
      activeRepo?.export_target_subsystem ||
      activeRepo?.subsystem_slug ||
      activeRepo?.service_group ||
      '';
    const repoDir =
      treeGroup?.export_target_repo_dir ||
      treeGroup?.git_repo_name ||
      activeRepo?.export_target_repo_dir ||
      activeFileMeta.git_repo_name ||
      '';

    return { dirSegments: [subSlug, repoDir, ...dirParts].filter(Boolean), fileName };
  }, [activeFileMeta, treeData, activeRepo]);

  const pipelineGovernPath =
    activeFileMeta?.git_repo_id || selectedRepoId
      ? `/proto-pipeline?stage=normalize&repo_id=${activeFileMeta?.git_repo_id || selectedRepoId}`
      : '/proto-pipeline?stage=normalize';

  return {
    gitRepos,
    setGitRepos,
    reposLoading,
    selectedRepoId,
    setSelectedRepoId,
    selectedBundleId,
    selectedRepo,
    selectedBundle,
    activeFileMeta,
    activeRepo,
    treeViewMode,
    setTreeViewMode: (m: TreeViewMode) => {
      skipInitialTreeFetchRef.current = false;
      setTreeViewMode(m);
    },
    treeData,
    treeLoading,
    loadingRepoId,
    loadingPackage,
    filters,
    setSearchText: (val: string) => {
      skipInitialTreeFetchRef.current = false;
      setFilters((prev) => ({ ...prev, searchText: val }));
    },
    setClosureOnly: (val: boolean) => {
      skipInitialTreeFetchRef.current = false;
      setFilters((prev) => ({ ...prev, closureOnly: val }));
    },
    setSubsystemFilter: (val: string) => {
      skipInitialTreeFetchRef.current = false;
      setFilters((prev) => ({ ...prev, subsystemFilter: val }));
      setSelectedRepoId(null);
    },
    treeExpansion,
    selectedFileId,
    highlightLine,
    contentData,
    contentLoading,
    sourceStageMode,
    setSourceStageMode,
    infoExpanded,
    setInfoExpanded,
    drawers,
    setDrawers,
    syncDispatching,
    normalizedViolations,
    distinctSubsystems,
    cleanSubsystems,
    cleanRelDisplay,
    breadcrumbInfo,
    pipelineGovernPath,
    loadTreeSummary,
    handleSelectRepo,
    handleSelectBundle,
    handleSelectFile,
    handleSelectLine,
    toggleSubsystem,
    toggleExpandRepoGroup,
    toggleFolder,
    toggleExpandPackageGroup,
    handleTriggerSync,
    handleReNormalize,
  };
}
