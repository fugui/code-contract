import React, { useState, useEffect } from 'react';
import {
  ChevronRight,
  Server,
  Layers,
  Cpu,
  Plus,
  Globe,
  Link2,
  Unlink,
  CheckCircle2,
  AlertTriangle,
  FileCode,
  Sparkles,
  BookOpen,
  SlidersHorizontal,
  X,
} from 'lucide-react';
import { Drawer, Modal, Pagination, TableToolbar, useClientTable } from '@code/common';
import { ModuleLink } from '../../components/ModuleLink';
import { useToast } from '../../utils/toast';
import {
  buildSuggestedPublishedName,
  getUtf8ByteLength,
  MAX_RUNTIME_SERVICE_NAME_BYTES,
  parseRuntimeServiceName,
} from '../../utils/serviceName';
import * as archApi from '../../api/arch';
import { ProtoServiceSelectorField, type ProtoServiceInputMode } from './ProtoServiceSelectorField';
import type {
  Module,
  ModuleService,
  ModuleDependency,
  AvailableServiceItem,
  ClaimableProtoServiceItem,
  ServiceContract,
  Subsystem,
  FunctionalGroupTreeNode,
  Process,
  ArchProcess,
  ModuleProcessBindingDTO,
  BindingRecommendationsResponseDTO,
} from '../../types';

export type ModuleDetailTabKey = 'services' | 'bindings' | 'recommendations' | 'docs';

export interface ModuleContractDetailPaneProps {
  modules?: Module[];
  selectedModuleId?: string;
  onSelectModule: (id: string) => void;
  selectedModule: Module | null;
  services: ModuleService[];
  dependencies: ModuleDependency[];
  allProcesses: Process[];
  archProcesses?: ArchProcess[];
  bindings?: ModuleProcessBindingDTO[];
  isAdmin: boolean;
  currentSubsystem?: Subsystem | null;
  currentGroup?: FunctionalGroupTreeNode | null;
  onCreateModule?: () => void;
  onEditModule?: (mod: Module) => void;
  onDeleteModule?: (id: string) => void;
  onEditProfile?: (mod: Module) => void;
  onViewProcess?: (processId: string) => void;
  onViewArchProcess?: (archProcessId: string | number) => void;
  onCreateService: (data: {
    service_name: string;
    contract_id?: string | number | null;
    impl_key?: string | null;
    diff_ignore_paths?: string[];
    is_noise_service?: boolean;
    description?: string;
  }) => Promise<void>;
  onUpdateServiceIgnorePaths: (serviceId: string, paths: string[]) => Promise<void>;
  onToggleServiceNoise?: (svc: ModuleService) => Promise<void>;
  onDeleteService: (serviceId: string) => Promise<void>;
  onCreateDependency: (data: {
    is_external: boolean;
    external_system?: string;
    external_service?: string;
    service_id?: string;
    contract_id?: string | number;
    description?: string;
  }) => Promise<void>;
  onDeleteDependency: (depId: string) => Promise<void>;
  onBindProcess?: (moduleId: string, processId: string | null) => Promise<void>;
  onBindingChanged?: () => Promise<void> | void;
  onRefreshModuleData?: () => Promise<void> | void;
}

export const ModuleContractDetailPane: React.FC<ModuleContractDetailPaneProps> = ({
  modules,
  onSelectModule,
  selectedModule,
  services,
  dependencies,
  archProcesses = [],
  bindings: propBindings,
  isAdmin,
  currentSubsystem,
  currentGroup,
  onEditProfile,
  onViewProcess,
  onViewArchProcess,
  onCreateService,
  onUpdateServiceIgnorePaths,
  onToggleServiceNoise,
  onDeleteService,
  onCreateDependency,
  onDeleteDependency,
  onBindingChanged,
  onRefreshModuleData,
}) => {
  // 内联编辑忽略路径状态
  const toast = useToast();
  const [editingServiceId, setEditingServiceId] = useState<string | null>(null);
  const [ignorePathInput, setIgnorePathInput] = useState<string>('');

  // 依赖拦截详情 Modal 状态
  const [blockedService, setBlockedService] = useState<ModuleService | null>(null);

  const handleDeleteServiceClick = (svc: ModuleService) => {
    if ((svc.downstream_count || 0) > 0) {
      setBlockedService(svc);
      toast.warning(`服务契约 [${svc.service_name}] 正在被其他模块依赖消费，无法直接删除`);
      return;
    }
    void onDeleteService(svc.id);
  };

  // 1. 声明供给服务 Drawer
  const [isProvideDrawerOpen, setIsProvideDrawerOpen] = useState(false);
  const [provideSubmitting, setProvideSubmitting] = useState(false);
  const [provideMode, setProvideMode] = useState<ProtoServiceInputMode>('CLAIM');
  const [claimableServices, setClaimableServices] = useState<ClaimableProtoServiceItem[]>([]);
  const [loadingClaimable, setLoadingClaimable] = useState(false);
  const [provideForm, setProvideForm] = useState({
    service_name: '',
    impl_key: '',
    published_service_name: '',
    diff_ignore_paths: '',
    is_noise_service: false,
    description: '',
  });
  const [includeProtoPackage, setIncludeProtoPackage] = useState(false);

  // M20 接口契约库 (CONTRACT_LIB) 相关状态
  const isContractLib = selectedModule?.module_kind === 'CONTRACT_LIB';
  const [contracts, setContracts] = useState<ServiceContract[]>([]);
  const [loadingContracts, setLoadingContracts] = useState(false);
  const [selectedContractId, setSelectedContractId] = useState<string | number | null>(null);
  const [selectedContractDetail, setSelectedContractDetail] = useState<ServiceContract | null>(null);
  const [isContractDrawerOpen, setIsContractDrawerOpen] = useState(false);
  const [contractSubmitting, setContractSubmitting] = useState(false);
  const [contractMode, setContractMode] = useState<ProtoServiceInputMode>('CLAIM');
  const [contractForm, setContractForm] = useState({
    service_name: '',
    impl_key_label: '',
    description: '',
  });

  // ADR-16 v2.0 存量独占服务归入多实现契约 Modal 状态
  const [attachModalOpen, setAttachModalOpen] = useState(false);
  const [attachSubmitting, setAttachSubmitting] = useState(false);
  const [attachTargetContractId, setAttachTargetContractId] = useState<string>('');
  const [attachExclusiveOptions, setAttachExclusiveOptions] = useState<AvailableServiceItem[]>([]);
  const [attachForm, setAttachForm] = useState({
    service_id: '',
    impl_key: '',
    convert_dependents_to_dispatch: true,
  });

  // 全系统已登记多实现契约缓存（供普通业务模块在声明服务时自动检测）
  const [allContracts, setAllContracts] = useState<ServiceContract[]>([]);

  const loadContracts = React.useCallback(async (moduleId: string) => {
    setLoadingContracts(true);
    try {
      const res = await archApi.listServiceContracts({ definer_module_id: moduleId });
      const items = res.items ?? [];
      setContracts(items);
      if (items.length > 0 && !selectedContractId) {
        setSelectedContractId(items[0].id);
      }
    } catch {
      setContracts([]);
    } finally {
      setLoadingContracts(false);
    }
  }, [selectedContractId]);

  const loadAllContracts = React.useCallback(async () => {
    try {
      const res = await archApi.listServiceContracts({ page_size: 200 });
      setAllContracts(res.items ?? []);
    } catch {
      setAllContracts([]);
    }
  }, []);

  useEffect(() => {
    if (selectedModule?.id && isContractLib) {
      void loadContracts(selectedModule.id);
    }
  }, [selectedModule?.id, isContractLib, loadContracts]);

  useEffect(() => {
    void loadAllContracts();
  }, [loadAllContracts]);

  // 打开声明供给服务或登记多实现契约抽屉时自动加载已激活的 Proto 服务
  useEffect(() => {
    if (isProvideDrawerOpen || isContractDrawerOpen) {
      setLoadingClaimable(true);
      void archApi
        .listClaimableProtoServices()
        .then((res) => {
          setClaimableServices(res.items ?? []);
        })
        .catch(() => {
          setClaimableServices([]);
        })
        .finally(() => {
          setLoadingClaimable(false);
        });
      void loadAllContracts();
    }
  }, [isProvideDrawerOpen, isContractDrawerOpen, loadAllContracts]);

  const selectedClaimableItem = claimableServices.find(
    (s) => s.service_name === provideForm.service_name
  );
  const selectedContractClaimableItem = claimableServices.find(
    (s) => s.service_name === contractForm.service_name
  );
  const isContractClaimConflict =
    contractMode === 'CLAIM' &&
    Boolean(
      selectedContractClaimableItem?.is_claimed ||
        selectedContractClaimableItem?.is_multi_impl ||
        (contractForm.service_name &&
          allContracts.some((c) => c.service_name === contractForm.service_name))
    );
  const matchedContract = allContracts.find(
    (c) => c.service_name === provideForm.service_name
  );
  const effectiveProvideServiceName = matchedContract
    ? (provideForm.published_service_name.trim() || matchedContract.service_name)
    : provideForm.service_name.trim();
  const provideServiceNameBytes = getUtf8ByteLength(effectiveProvideServiceName);
  const provideServiceNameTooLong = provideServiceNameBytes > MAX_RUNTIME_SERVICE_NAME_BYTES;

  // 2. 添加服务依赖 Drawer
  const [isDependDrawerOpen, setIsDependDrawerOpen] = useState(false);
  const [dependSubmitting, setDependSubmitting] = useState(false);
  const [dependType, setDependType] = useState<'INTERNAL' | 'EXTERNAL'>('INTERNAL');
  const [dependForm, setDependForm] = useState({
    service_id: '',
    contract_id: '',
    depend_mode: 'DISPATCH' as 'DISPATCH' | 'SPECIFIC',
    external_system: '',
    external_service: '',
    description: '',
  });
  const [availableServices, setAvailableServices] = useState<AvailableServiceItem[]>([]);
  const [loadingAvailable, setLoadingAvailable] = useState(false);

  const selectedContract = contracts.find((c) => String(c.id) === String(selectedContractId)) || contracts[0] || null;
  const effectiveContractDetail =
    selectedContractDetail && selectedContract && String(selectedContractDetail.id) === String(selectedContract.id)
      ? selectedContractDetail
      : selectedContract;
  const selectedAvailableService = availableServices.find((s) => String(s.service_id) === String(dependForm.service_id));

  const contractsTable = useClientTable(contracts, {
    defaultPageSize: 15,
    resetKey: selectedModule?.id ?? '',
    searchFields: (ct) => [ct.service_name, ct.impl_key_label, ct.description],
  });

  const provideTable = useClientTable(services, {
    defaultPageSize: 15,
    resetKey: selectedModule?.id ?? '',
    defaultFilters: { kind: 'ALL' },
    searchFields: (svc) => [
      svc.service_name,
      svc.contract_service_name,
      svc.impl_key,
      svc.description,
      ...(svc.diff_ignore_paths ?? []),
      ...(svc.downstream_modules ?? []),
    ],
    filterPredicates: {
      kind: (svc, val) => {
        if (val === 'NOISE') return Boolean(svc.is_noise_service);
        if (val === 'MULTI_IMPL') return Boolean(svc.contract_id);
        return true;
      },
    },
  });

  const dependTable = useClientTable(dependencies, {
    defaultPageSize: 15,
    resetKey: selectedModule?.id ?? '',
    defaultFilters: { kind: 'ALL' },
    searchFields: (dep) => {
      const isContractDispatch = Boolean(dep.contract_id && (dep.contract || !dep.service_id));
      const svcName = dep.is_external
        ? dep.external_service
        : isContractDispatch
          ? dep.contract?.service_name || dep.contract_id
          : dep.service?.service_name || dep.service_id;
      const providerMod = isContractDispatch ? dep.contract?.definer_module : dep.provider_module;
      return [
        svcName,
        dep.external_system,
        providerMod?.name,
        providerMod?.code,
        providerMod?.subsystem?.name,
        dep.description,
      ];
    },
    filterPredicates: {
      kind: (dep, val) => {
        if (val === 'EXTERNAL') return Boolean(dep.is_external);
        if (val === 'DISPATCH') return Boolean(dep.contract_id && (dep.contract || !dep.service_id));
        if (val === 'INTERNAL') return !dep.is_external;
        return true;
      },
    },
  });

  const loadContractDetail = React.useCallback(async (contractId: string | number) => {
    try {
      const detail = await archApi.getServiceContract(contractId);
      setSelectedContractDetail(detail);
    } catch {
      // ignore fallback to list summary
    }
  }, []);

  useEffect(() => {
    if (isContractLib && selectedContract?.id) {
      void loadContractDetail(selectedContract.id);
    } else {
      setSelectedContractDetail(null);
    }
  }, [isContractLib, selectedContract?.id, loadContractDetail]);

  // 辅助生成自定义运行期服务名见 utils/serviceName.ts (buildSuggestedPublishedName)

  // 打开“归入存量独占服务”弹窗
  const handleOpenAttachModal = (presetContractId?: string | number, presetServiceId?: string) => {
    setAttachTargetContractId(presetContractId ? String(presetContractId) : (allContracts[0]?.id ? String(allContracts[0].id) : ''));
    setAttachForm({
      service_id: presetServiceId || '',
      impl_key: '',
      convert_dependents_to_dispatch: true,
    });
    setAttachModalOpen(true);
    void archApi
      .listAvailableServices()
      .then((res) => {
        setAttachExclusiveOptions((res.items ?? []).filter((item) => !item.contract_id));
      })
      .catch(() => {
        setAttachExclusiveOptions([]);
      });
  };

  const handleSubmitAttach = async () => {
    if (!attachTargetContractId || !attachForm.service_id || !attachForm.impl_key.trim()) return;
    setAttachSubmitting(true);
    try {
      const res = await archApi.attachExclusiveToMultiImplContract(attachTargetContractId, {
        service_id: attachForm.service_id,
        impl_key: attachForm.impl_key.trim(),
        convert_dependents_to_dispatch: attachForm.convert_dependents_to_dispatch,
      });
      toast.success(
        `已将 [${res.implementation.service_name}] 归入契约 [${res.contract.service_name}]` +
          (res.converted_dependencies > 0 ? `，并同步转换 ${res.converted_dependencies} 条 DISPATCH 依赖` : '')
      );
      setAttachModalOpen(false);
      if (selectedModule?.id && isContractLib) {
        await loadContracts(selectedModule.id);
        if (selectedContract?.id) {
          await loadContractDetail(selectedContract.id);
        }
      }
      await loadAllContracts();
      await onRefreshModuleData?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '归入多实现契约失败');
    } finally {
      setAttachSubmitting(false);
    }
  };

  // 3. N:M 物理进程绑定与三通道智能推荐状态 (ADR-36)
  const [activeTab, setActiveTab] = useState<ModuleDetailTabKey>('services');
  const [loadedBindings, setLoadedBindings] = useState<ModuleProcessBindingDTO[]>([]);
  const [loadingBindings, setLoadingBindings] = useState(false);
  const [isProcessDrawerOpen, setIsProcessDrawerOpen] = useState(false);
  const [bindingSubmitting, setBindingSubmitting] = useState(false);
  const [selectedArchProcessIdsToBind, setSelectedArchProcessIdsToBind] = useState<string[]>([]);
  const [availableArchProcesses, setAvailableArchProcesses] = useState<ArchProcess[]>(archProcesses);
  const [recommendations, setRecommendations] = useState<BindingRecommendationsResponseDTO | null>(null);
  const [loadingRecs, setLoadingRecs] = useState(false);
  const [selectedRecKeys, setSelectedRecKeys] = useState<Set<string>>(new Set());
  const [recBusy, setRecBusy] = useState(false);

  const effectiveBindings = propBindings !== undefined ? propBindings : loadedBindings;
  const effectiveArchProcesses = archProcesses.length > 0 ? archProcesses : availableArchProcesses;

  const loadModuleBindingsAndRecs = React.useCallback(async (moduleId: string) => {
    if (!moduleId) return;
    if (typeof archApi.listArchBindings === 'function') {
      setLoadingBindings(true);
      try {
        const res = await archApi.listArchBindings({ module_element_id: moduleId });
        setLoadedBindings(res.items ?? []);
      } catch {
        setLoadedBindings([]);
      } finally {
        setLoadingBindings(false);
      }
    }
    if (typeof archApi.getBindingRecommendations === 'function') {
      setLoadingRecs(true);
      try {
        const recRes = await archApi.getBindingRecommendations({ module_element_id: moduleId });
        setRecommendations(recRes);
      } catch {
        setRecommendations(null);
      } finally {
        setLoadingRecs(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!selectedModule?.id) return;
    setSelectedRecKeys(new Set());
    void loadModuleBindingsAndRecs(selectedModule.id);
  }, [selectedModule?.id, loadModuleBindingsAndRecs]);

  useEffect(() => {
    if (!isProcessDrawerOpen || archProcesses.length > 0 || typeof archApi.listArchProcesses !== 'function') {
      return;
    }
    void archApi
      .listArchProcesses({ page_size: 200 })
      .then((res) => setAvailableArchProcesses(res.items ?? []))
      .catch(() => setAvailableArchProcesses([]));
  }, [isProcessDrawerOpen, archProcesses.length]);

  // 打开依赖抽屉时自动加载可用服务
  useEffect(() => {
    if (isDependDrawerOpen && selectedModule) {
      setLoadingAvailable(true);
      void archApi
        .listAvailableServices(selectedModule.id)
        .then((res) => {
          setAvailableServices(res.items ?? []);
        })
        .catch(() => {
          setAvailableServices([]);
        })
        .finally(() => {
          setLoadingAvailable(false);
        });
    }
  }, [isDependDrawerOpen, selectedModule]);

  useEffect(() => {
    if (isProcessDrawerOpen) {
      setSelectedArchProcessIdsToBind([]);
    }
  }, [isProcessDrawerOpen]);

  // 内联编辑忽略路径处理
  const handleStartEditPaths = (svc: ModuleService) => {
    setEditingServiceId(svc.id);
    setIgnorePathInput((svc.diff_ignore_paths ?? []).join(', '));
  };

  const handleSavePaths = async (svcId: string) => {
    const paths = ignorePathInput
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    await onUpdateServiceIgnorePaths(svcId, paths);
    setEditingServiceId(null);
  };

  // 提交供给服务
  const handleSubmitProvide = async () => {
    if (!provideForm.service_name.trim()) return;
    if (provideServiceNameTooLong) {
      toast.error(`运行期服务名 UTF-8 字节长度为 ${provideServiceNameBytes}B，超过 CROS 63B 上限`);
      return;
    }
    if (matchedContract && !provideForm.impl_key.trim()) {
      toast.error('实现多实现契约时，分支标识 (impl_key) 为必填项');
      return;
    }
    if (provideMode === 'CLAIM' && selectedClaimableItem?.is_claimed && !matchedContract) return;
    setProvideSubmitting(true);
    try {
      const paths = provideForm.diff_ignore_paths
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      await onCreateService({
        service_name: matchedContract
          ? (provideForm.published_service_name.trim() || matchedContract.service_name)
          : provideForm.service_name.trim(),
        contract_id: matchedContract ? matchedContract.id : undefined,
        impl_key: matchedContract ? provideForm.impl_key.trim() : undefined,
        diff_ignore_paths: paths,
        is_noise_service: provideForm.is_noise_service,
        description: provideForm.description.trim(),
      });
      setIsProvideDrawerOpen(false);
      setProvideForm({
        service_name: '',
        impl_key: '',
        published_service_name: '',
        diff_ignore_paths: '',
        is_noise_service: false,
        description: '',
      });
      setProvideMode('CLAIM');
    } finally {
      setProvideSubmitting(false);
    }
  };

  // 提交登记多实现服务契约 (CONTRACT_LIB)
  const handleSubmitContract = async () => {
    if (!selectedModule?.id) return;
    if (!contractForm.service_name.trim()) {
      toast.error('请输入或选择服务契约名称');
      return;
    }
    if (isContractClaimConflict) return;
    setContractSubmitting(true);
    try {
      await archApi.createServiceContract({
        definer_module_id: selectedModule.id,
        service_name: contractForm.service_name.trim(),
        impl_key_label: contractForm.impl_key_label.trim(),
        description: contractForm.description.trim(),
      });
      toast.success(`多实现契约 [${contractForm.service_name}] 登记成功`);
      setIsContractDrawerOpen(false);
      setContractForm({ service_name: '', impl_key_label: '', description: '' });
      setContractMode('CLAIM');
      await loadContracts(selectedModule.id);
      await loadAllContracts();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '登记服务契约失败');
    } finally {
      setContractSubmitting(false);
    }
  };

  const handleDeleteContract = async (id: string | number) => {
    try {
      await archApi.deleteServiceContract(id);
      toast.success('服务契约已删除');
      if (selectedModule?.id) {
        await loadContracts(selectedModule.id);
      }
      await loadAllContracts();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除契约失败');
    }
  };

  // 提交依赖服务
  const handleSubmitDepend = async () => {
    setDependSubmitting(true);
    try {
      if (dependType === 'INTERNAL') {
        const target = availableServices.find((s) => String(s.service_id) === String(dependForm.service_id));
        if (target?.contract_id && dependForm.depend_mode === 'DISPATCH') {
          await onCreateDependency({
            is_external: false,
            contract_id: target.contract_id,
            description: dependForm.description.trim(),
          });
        } else {
          await onCreateDependency({
            is_external: false,
            service_id: dependForm.service_id,
            description: dependForm.description.trim(),
          });
        }
      } else {
        await onCreateDependency({
          is_external: true,
          external_system: dependForm.external_system.trim(),
          external_service: dependForm.external_service.trim(),
          description: dependForm.description.trim(),
        });
      }
      setIsDependDrawerOpen(false);
      setDependForm({
        service_id: '',
        contract_id: '',
        depend_mode: 'DISPATCH',
        external_system: '',
        external_service: '',
        description: '',
      });
    } finally {
      setDependSubmitting(false);
    }
  };

  // 提交 N:M 标准物理进程绑定
  const handleSubmitBindProcess = async () => {
    if (!selectedModule || selectedArchProcessIdsToBind.length === 0) return;
    setBindingSubmitting(true);
    try {
      if (selectedArchProcessIdsToBind.length === 1) {
        await archApi.createArchBinding({
          module_element_id: selectedModule.id,
          arch_process_id: selectedArchProcessIdsToBind[0],
          binding_source: 'MANUAL',
          confidence: 'HIGH',
        });
      } else {
        await archApi.batchCreateArchBindings(
          selectedArchProcessIdsToBind.map((apId) => ({
            module_element_id: selectedModule.id,
            arch_process_id: apId,
            binding_source: 'MANUAL',
            confidence: 'HIGH',
          }))
        );
      }
      toast.success(`已新增 ${selectedArchProcessIdsToBind.length} 条物理进程绑定`);
      setIsProcessDrawerOpen(false);
      setSelectedArchProcessIdsToBind([]);
      await loadModuleBindingsAndRecs(selectedModule.id);
      await onBindingChanged?.();
      await onRefreshModuleData?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '绑定标准物理进程失败');
    } finally {
      setBindingSubmitting(false);
    }
  };

  // 解除单条 N:M 物理进程绑定
  const handleDeleteBinding = async (bindingId: number) => {
    if (!selectedModule) return;
    try {
      await archApi.deleteArchBinding(bindingId);
      toast.success('已解除物理进程绑定');
      await loadModuleBindingsAndRecs(selectedModule.id);
      await onBindingChanged?.();
      await onRefreshModuleData?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '解除绑定失败');
    }
  };

  const handleConfirmSelectedRecs = async () => {
    if (!selectedModule || !recommendations || selectedRecKeys.size === 0) return;
    setRecBusy(true);
    try {
      const items = [
        ...(recommendations.process_module_recs || [])
          .filter((r) => selectedRecKeys.has(r.rec_key))
          .map((r) => ({
            kind: 'PROCESS_MODULE' as const,
            module_element_id: r.module_element_id,
            arch_process_id: r.arch_process_id,
            binding_source: r.binding_source,
            confidence: r.confidence,
            artifact_hint: r.artifact_hint,
          })),
        ...(recommendations.service_claim_recs || [])
          .filter((r) => selectedRecKeys.has(r.rec_key))
          .map((r) => ({
            kind: 'SERVICE_CLAIM' as const,
            module_element_id: r.module_element_id,
            service_id: r.service_id,
            auto_bind_process: true,
            binding_source: r.binding_source,
            confidence: r.confidence,
            artifact_hint: r.artifact_hint,
          })),
      ];
      const res = await archApi.confirmBindingRecommendations(items);
      toast.success(`已确认 ${res.confirmed_binding_count} 条绑定、${res.confirmed_claim_count} 条服务认领`);
      setSelectedRecKeys(new Set());
      await loadModuleBindingsAndRecs(selectedModule.id);
      await onBindingChanged?.();
      await onRefreshModuleData?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '确认智能推荐失败');
    } finally {
      setRecBusy(false);
    }
  };

  const handleIgnoreSelectedRecs = async (keys?: string[]) => {
    if (!selectedModule) return;
    const targetKeys = keys && keys.length > 0 ? keys : Array.from(selectedRecKeys);
    if (targetKeys.length === 0) return;
    setRecBusy(true);
    try {
      await archApi.ignoreBindingRecommendations(targetKeys);
      toast.success(`已忽略 ${targetKeys.length} 条推荐建议`);
      setSelectedRecKeys(new Set());
      await loadModuleBindingsAndRecs(selectedModule.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '忽略智能推荐失败');
    } finally {
      setRecBusy(false);
    }
  };

  return (
    <div className="code-module-pane" data-testid="module-contract-detail-pane">
      {/* 顶部面包屑与快捷操作栏 */}
      <div className="code-module-breadcrumb-bar">
        <div className="code-module-breadcrumb">
          <span className="code-module-breadcrumb__item">架构根节点</span>
          {(currentSubsystem || selectedModule?.subsystem) && (
            <>
              <ChevronRight size={13} className="code-module-breadcrumb__sep" />
              <span className="code-module-breadcrumb__item">
                {currentSubsystem?.name || selectedModule?.subsystem?.name}
              </span>
            </>
          )}
          {(currentGroup || selectedModule?.group) && (
            <>
              <ChevronRight size={13} className="code-module-breadcrumb__sep" />
              <span
                className={`code-module-breadcrumb__item ${
                  !selectedModule ? 'code-module-breadcrumb__item--current' : ''
                }`}
              >
                {currentGroup?.name || selectedModule?.group?.name}
              </span>
            </>
          )}
          {selectedModule && (
            <>
              <ChevronRight size={13} className="code-module-breadcrumb__sep" />
              <span className="code-module-breadcrumb__item code-module-breadcrumb__item--current">
                {selectedModule.name}
              </span>
            </>
          )}
        </div>

        <span className="code-badge code-badge--secondary" title="逻辑模块元数据由 CodeBench 平台统一维护">
          CodeBench 只读真值
        </span>
      </div>

      {/* 模块主体内容 */}
      {selectedModule ? (
        <div className="code-module-pane__body" style={{ display: 'flex', flexDirection: 'column', gap: '1.25rem' }}>
          {selectedModule.status === 'DETACHED' && (
            <div
              className="code-alert-banner code-alert-banner--warning"
              data-testid="module-detached-banner"
              style={{ padding: '0.65rem 0.9rem', fontSize: '0.82rem' }}
            >
              <AlertTriangle size={15} />
              <span>该模块在 CodeBench 平台中已标记为 DETACHED（已删除或移出当前产品），历史绑定与契约仍保留供审计与手动清理。</span>
            </div>
          )}

          {/* 上半部分：模块基本信息与物理进程装配概览（表单风格卡片） */}
          <div className="code-module-form-card">
            {/* 卡片头部 */}
            <div className="code-module-form-header">
              <div className="code-module-form-title-group">
                <div className="code-module-form-title-row">
                  <h3 className="code-module-form-title">{selectedModule.name}</h3>
                  <span className="code-badge code-badge--info code-font-mono">{selectedModule.code}</span>
                  {isContractLib ? (
                    <span className="code-badge code-badge--primary" data-testid="module-kind-badge" title="接口契约库：仅定义 .pb 契约，供跨进程业务模块多实现">
                      «interface» 接口契约库
                    </span>
                  ) : effectiveBindings.length > 0 || selectedModule.process ? (
                    <span className="code-badge code-badge--success" title="该功能模块已关联标准物理进程">
                      <CheckCircle2 size={12} style={{ marginRight: '0.25rem' }} />
                      已装载物理进程 ({effectiveBindings.length || 1})
                    </span>
                  ) : (
                    <span className="code-badge code-badge--secondary" title="未关联物理进程，处于逻辑定义阶段">
                      <AlertTriangle size={12} style={{ marginRight: '0.25rem' }} />
                      未装载进程 (逻辑定义)
                    </span>
                  )}
                </div>
                <p className="code-module-form-desc">{selectedModule.description || '暂无模块描述信息'}</p>
              </div>

              {isAdmin && onEditProfile && (
                <div className="code-module-form-actions">
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    onClick={() => onEditProfile(selectedModule)}
                    data-testid="edit-module-profile-btn"
                  >
                    <SlidersHorizontal size={12} /> 配置契约属性
                  </button>
                </div>
              )}
            </div>

            {/* 表单排版双列区域 */}
            <div className="code-module-form-sections">
              {/* 区块 1：CodeBench 逻辑架构只读元数据 */}
              <div className="code-module-form-section" data-testid="codebench-readonly-metadata">
                <div className="code-module-form-section-header">
                  <div className="code-module-form-section-title">
                    <Layers size={15} style={{ color: 'var(--color-primary)' }} />
                    逻辑架构元数据 (CodeBench 只读)
                  </div>
                  <span className="code-text-xs code-color-muted">
                    {selectedModule.layer_level ? `L${selectedModule.layer_level}` : '继承子系统层级'}
                  </span>
                </div>

                <div className="code-module-form-field-list">
                  <div className="code-module-form-field">
                    <span className="code-module-form-field__label">模块名称:</span>
                    <span className="code-module-form-field__val" style={{ fontWeight: 600 }}>
                      {selectedModule.name}
                    </span>
                  </div>
                  <div className="code-module-form-field">
                    <span className="code-module-form-field__label">模块编码:</span>
                    <span className="code-module-form-field__val code-font-mono code-color-primary">
                      {selectedModule.code}
                    </span>
                  </div>
                  <div className="code-module-form-field">
                    <span className="code-module-form-field__label">所属子系统:</span>
                    <span className="code-module-form-field__val">
                      {currentSubsystem?.name || selectedModule.subsystem?.name || '-'}
                    </span>
                  </div>
                  <div className="code-module-form-field">
                    <span className="code-module-form-field__label">功能组路径:</span>
                    <span className="code-module-form-field__val">
                      {currentGroup?.path || currentGroup?.name || selectedModule.group?.name || '直挂子系统'}
                    </span>
                  </div>
                  <div className="code-module-form-field">
                    <span className="code-module-form-field__label">模块负责人:</span>
                    <span className="code-module-form-field__val">
                      {selectedModule.owner_name || '平台管理员'}
                      {selectedModule.related_developers && selectedModule.related_developers.length > 0
                        ? ` · 协同研发 ${selectedModule.related_developers.length} 人`
                        : ''}
                    </span>
                  </div>
                  {(selectedModule.subdirectory || selectedModule.artifacts || selectedModule.fd_code) && (
                    <div className="code-module-form-field">
                      <span className="code-module-form-field__label">构建/目录线索:</span>
                      <span className="code-module-form-field__val code-font-mono code-text-xs">
                        {[
                          selectedModule.subdirectory ? `dir:${selectedModule.subdirectory}` : '',
                          selectedModule.artifacts ? `bin:${selectedModule.artifacts}` : '',
                          selectedModule.fd_code ? `FD:${selectedModule.fd_code}` : '',
                        ]
                          .filter(Boolean)
                          .join(' | ')}
                      </span>
                    </div>
                  )}
                </div>
              </div>

              {/* 区块 2：物理进程装载全貌表单 (N:M 绑定) 或 接口契约库特性 (CONTRACT_LIB) */}
              {isContractLib ? (
                <div className="code-module-form-section" data-testid="contract-lib-info-section">
                  <div className="code-module-form-section-header">
                    <div className="code-module-form-section-title">
                      <FileCode size={15} style={{ color: 'var(--color-primary)' }} />
                      接口契约库特性 (CONTRACT_LIB)
                    </div>
                  </div>
                  <div className="code-module-form-field-list">
                    <div className="code-module-form-field">
                      <span className="code-module-form-field__label">契约模式:</span>
                      <span className="code-module-form-field__val">
                        <span className="code-badge code-badge--info">«interface» 共享 IDL 契约库</span>
                      </span>
                    </div>
                    <div className="code-module-form-field">
                      <span className="code-module-form-field__label">装载特性:</span>
                      <span className="code-module-form-field__val code-color-muted">
                        不绑定特定宿主进程。契约由具体业务模块在各自互斥进程中实现落地。
                      </span>
                    </div>
                  </div>
                </div>
              ) : (
                <div className="code-module-form-section" data-testid="nm-process-binding-summary">
                  <div className="code-module-form-section-header">
                    <div className="code-module-form-section-title">
                      <Server size={15} style={{ color: 'var(--color-primary)' }} />
                      物理进程装配全貌 (N:M)
                    </div>
                    {isAdmin && (
                      <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem' }}>
                        <button
                          type="button"
                          className="code-btn code-btn--primary code-btn--xs"
                          onClick={() => setIsProcessDrawerOpen(true)}
                          data-testid="open-bind-process-drawer-btn"
                          title="将此功能模块绑定到一个或多个标准架构进程"
                        >
                          <Link2 size={11} /> 绑定标准进程
                        </button>
                      </div>
                    )}
                  </div>

                  <div className="code-module-form-field-list">
                    <div className="code-module-form-field">
                      <span className="code-module-form-field__label">标准架构进程:</span>
                      <span className="code-module-form-field__val">
                        {effectiveBindings.length > 0 ? (
                          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.4rem' }}>
                            {effectiveBindings.map((b) => (
                              <span
                                key={b.id}
                                className="code-badge code-badge--info"
                                style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
                                data-testid={`bound-process-chip-${b.arch_process_id}`}
                              >
                                <button
                                  type="button"
                                  className="code-btn-text"
                                  onClick={() => onViewArchProcess?.(b.arch_process_id)}
                                  title="定位至物理进程蓝图"
                                  style={{ fontWeight: 600 }}
                                >
                                  {b.arch_process_name} ({b.arch_process_code})
                                </button>
                                <span className="code-text-xs code-color-muted">[{b.binding_source}]</span>
                                {isAdmin && (
                                  <button
                                    type="button"
                                    className="code-btn-text"
                                    onClick={() => void handleDeleteBinding(b.id)}
                                    title="解除该物理进程绑定"
                                    data-testid={`unbind-binding-chip-${b.id}`}
                                  >
                                    <X size={11} />
                                  </button>
                                )}
                              </span>
                            ))}
                          </div>
                        ) : selectedModule.arch_process ? (
                          <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                            <span className="code-font-mono" style={{ fontWeight: 600, color: 'var(--color-primary)' }}>
                              {selectedModule.arch_process.name} ({selectedModule.arch_process.code}
                              {selectedModule.arch_process.default_listen_port
                                ? `:${selectedModule.arch_process.default_listen_port}`
                                : ''}
                              )
                            </span>
                            <button
                              type="button"
                              className="code-btn code-btn--secondary code-btn--xs"
                              onClick={() =>
                                onViewArchProcess?.(
                                  selectedModule.arch_process?.id || selectedModule.arch_process_id!
                                )
                              }
                              data-testid="goto-arch-process-btn"
                            >
                              查看物理进程树
                            </button>
                          </div>
                        ) : (
                          <span className="code-color-muted">未绑定标准架构进程</span>
                        )}
                      </span>
                    </div>

                    {selectedModule.process && (
                      <div className="code-module-form-field">
                        <span className="code-module-form-field__label">承载进程实例:</span>
                        <span className="code-module-form-field__val">
                          <ModuleLink
                            to={`/agents?scope=${selectedModule.process.agent?.scope || 'PRIVATE'}&agent_id=${selectedModule.process.agent_id || selectedModule.process.agent?.id || ''}&process_id=${selectedModule.process.id}`}
                            className="code-process-link code-badge-link"
                            data-testid="link-process-bloodline"
                          >
                            <Server size={14} />
                            {selectedModule.process.name}
                          </ModuleLink>
                          <span className="code-badge code-badge--info" style={{ marginLeft: 6 }}>
                            {selectedModule.process.listen_port > 0
                              ? `Port: ${selectedModule.process.listen_port}`
                              : '纯客户端'}
                          </span>
                        </span>
                      </div>
                    )}

                    <div className="code-module-form-field">
                      <span className="code-module-form-field__label">绑定总数:</span>
                      <span className="code-module-form-field__val">
                        {effectiveBindings.length > 0
                          ? `共绑定 ${effectiveBindings.length} 个标准物理进程 (支持 1:N 多宿主部署)`
                          : selectedModule.process
                          ? '兼容挂载 1 个运行期进程'
                          : '尚未绑定（可点击右上角绑定或从「智能推荐」确认）'}
                      </span>
                    </div>
                  </div>
                </div>
              )}
          </div>
        </div>

          {/* 4-Tab 治理工作台切分条 */}
          <div className="code-arch-segmented" role="tablist" data-testid="module-detail-tabs">
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'services'}
              className={`code-arch-segmented__item ${activeTab === 'services' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => setActiveTab('services')}
              data-testid="module-tab-services"
            >
              服务供给与依赖 ({services.length} / {dependencies.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'bindings'}
              className={`code-arch-segmented__item ${activeTab === 'bindings' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => setActiveTab('bindings')}
              data-testid="module-tab-bindings"
            >
              N:M 物理绑定 ({effectiveBindings.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'recommendations'}
              className={`code-arch-segmented__item ${activeTab === 'recommendations' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => setActiveTab('recommendations')}
              data-testid="module-tab-recommendations"
            >
              <Sparkles size={13} style={{ marginRight: 4, verticalAlign: 'text-bottom' }} />
              智能推荐 ({recommendations?.total_count ?? selectedModule.recommendation_count ?? 0})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'docs'}
              className={`code-arch-segmented__item ${activeTab === 'docs' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => setActiveTab('docs')}
              data-testid="module-tab-docs"
            >
              <BookOpen size={13} style={{ marginRight: 4, verticalAlign: 'text-bottom' }} />
              关联代码与契约文档
            </button>
          </div>

          {activeTab === 'bindings' && (
            <div className="code-service-section" data-testid="module-nm-bindings-tab">
              <div className="code-service-section-header">
                <div className="code-service-section-title-wrap">
                  <div className="code-service-section-title-row">
                    <h4 className="code-service-section-title">N:M 物理进程绑定列表</h4>
                    <span className="code-badge code-badge--info">{effectiveBindings.length} 条绑定</span>
                  </div>
                  <p className="code-service-section-desc">
                    支持同进程承载多模块（合并进程部署）与单模块部署至多标准进程（多实例/多区域部署）。CONTRACT_LIB 不可绑定物理进程。
                  </p>
                </div>
                {isAdmin && !isContractLib && (
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--xs"
                    onClick={() => setIsProcessDrawerOpen(true)}
                  >
                    <Plus size={13} /> 新增进程绑定
                  </button>
                )}
              </div>

              {isContractLib ? (
                <div className="code-empty-pane code-p-md">
                  接口契约库 (CONTRACT_LIB) 仅定义抽象契约，不允许绑定物理进程。
                </div>
              ) : (
                <div className="code-table-wrapper">
                  <table className="code-table">
                    <thead>
                      <tr>
                        <th>标准物理进程</th>
                        <th>绑定来源</th>
                        <th>置信度</th>
                        <th>证据提示</th>
                        <th>生命周期</th>
                        {isAdmin && <th>操作</th>}
                      </tr>
                    </thead>
                    <tbody>
                      {loadingBindings ? (
                        <tr>
                          <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">正在加载 N:M 物理绑定...</td>
                        </tr>
                      ) : effectiveBindings.length === 0 ? (
                        <tr>
                          <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">暂无标准物理进程绑定</td>
                        </tr>
                      ) : (
                        effectiveBindings.map((b) => (
                          <tr key={b.id}>
                            <td>
                              <button
                                type="button"
                                className="code-process-link"
                                onClick={() => onViewArchProcess?.(b.arch_process_id)}
                              >
                                <Server size={13} /> {b.arch_process_name} ({b.arch_process_code})
                              </button>
                            </td>
                            <td>
                              <span className="code-badge code-badge--secondary">{b.binding_source}</span>
                            </td>
                            <td>
                              <span className={`code-badge ${b.confidence === 'HIGH' ? 'code-badge--success' : 'code-badge--warning'}`}>
                                {b.confidence || '-'}
                              </span>
                            </td>
                            <td className="code-font-mono code-text-xs">{b.artifact_hint || '-'}</td>
                            <td>{b.arch_process_lifecycle || '-'}</td>
                            {isAdmin && (
                              <td>
                                <button
                                  type="button"
                                  className="code-btn code-btn--danger code-btn--xs"
                                  onClick={() => void handleDeleteBinding(b.id)}
                                >
                                  <Unlink size={11} /> 解绑
                                </button>
                              </td>
                            )}
                          </tr>
                        ))
                      )}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}

          {activeTab === 'recommendations' && (
            <div className="code-service-section" data-testid="module-recommendations-tab">
              <div className="code-service-section-header">
                <div className="code-service-section-title-wrap">
                  <div className="code-service-section-title-row">
                    <h4 className="code-service-section-title">三通道智能绑定与服务认领推荐</h4>
                    <span className="code-badge code-badge--info">
                      高置信 {recommendations?.high_confidence_count ?? 0} / 总计 {recommendations?.total_count ?? 0}
                    </span>
                  </div>
                  <p className="code-service-section-desc">
                    综合构建产物匹配、Agent `.so` 内存映射采样与 Proto 接口闭环推导生成的候选关联（纯只读建议，须人工点击确认后落库）。
                  </p>
                </div>
                {isAdmin && selectedRecKeys.size > 0 && (
                  <div style={{ display: 'flex', gap: '0.4rem' }}>
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--xs"
                      disabled={recBusy}
                      onClick={() => void handleConfirmSelectedRecs()}
                      data-testid="module-confirm-recs-btn"
                    >
                      确认所选 ({selectedRecKeys.size})
                    </button>
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--xs"
                      disabled={recBusy}
                      onClick={() => void handleIgnoreSelectedRecs()}
                      data-testid="module-ignore-recs-btn"
                    >
                      忽略所选
                    </button>
                  </div>
                )}
              </div>

              {loadingRecs ? (
                <div className="code-empty-pane code-p-md">正在计算推荐关联...</div>
              ) : !recommendations || recommendations.total_count === 0 ? (
                <div className="code-empty-pane code-p-md">当前模块暂无待确认的绑定或认领推荐</div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: '0.6rem' }}>
                  {(recommendations.process_module_recs || []).map((rec) => (
                    <div
                      key={rec.rec_key}
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        padding: '0.6rem 0.75rem',
                        border: '1px solid var(--color-border-primary)',
                        borderRadius: 'var(--radius-sm, 6px)',
                        gap: '0.75rem',
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: '0.6rem', minWidth: 0 }}>
                        <input
                          type="checkbox"
                          checked={selectedRecKeys.has(rec.rec_key)}
                          onChange={() => {
                            setSelectedRecKeys((prev) => {
                              const next = new Set(prev);
                              if (next.has(rec.rec_key)) next.delete(rec.rec_key);
                              else next.add(rec.rec_key);
                              return next;
                            });
                          }}
                        />
                        <div>
                          <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem', flexWrap: 'wrap' }}>
                            <strong>绑定进程: {rec.arch_process_name} ({rec.arch_process_code})</strong>
                            <span className="code-badge code-badge--secondary">{rec.binding_source}</span>
                            <span className={`code-badge ${rec.confidence === 'HIGH' ? 'code-badge--success' : 'code-badge--warning'}`}>
                              {rec.confidence}
                            </span>
                          </div>
                          <div className="code-text-xs code-color-muted">{rec.evidence || rec.artifact_hint}</div>
                        </div>
                      </div>
                      {isAdmin && (
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          disabled={recBusy}
                          onClick={() => void handleIgnoreSelectedRecs([rec.rec_key])}
                        >
                          忽略
                        </button>
                      )}
                    </div>
                  ))}
                  {(recommendations.service_claim_recs || []).map((rec) => (
                    <div
                      key={rec.rec_key}
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        padding: '0.6rem 0.75rem',
                        border: '1px solid var(--color-border-primary)',
                        borderRadius: 'var(--radius-sm, 6px)',
                        gap: '0.75rem',
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: '0.6rem', minWidth: 0 }}>
                        <input
                          type="checkbox"
                          checked={selectedRecKeys.has(rec.rec_key)}
                          onChange={() => {
                            setSelectedRecKeys((prev) => {
                              const next = new Set(prev);
                              if (next.has(rec.rec_key)) next.delete(rec.rec_key);
                              else next.add(rec.rec_key);
                              return next;
                            });
                          }}
                        />
                        <div>
                          <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem', flexWrap: 'wrap' }}>
                            <strong>认领服务: {rec.service_name}</strong>
                            <span className="code-badge code-badge--secondary">{rec.binding_source}</span>
                            <span className={`code-badge ${rec.confidence === 'HIGH' ? 'code-badge--success' : 'code-badge--warning'}`}>
                              {rec.confidence}
                            </span>
                          </div>
                          <div className="code-text-xs code-color-muted">{rec.evidence || rec.artifact_hint}</div>
                        </div>
                      </div>
                      {isAdmin && (
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          disabled={recBusy}
                          onClick={() => void handleIgnoreSelectedRecs([rec.rec_key])}
                        >
                          忽略
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}

          {activeTab === 'docs' && (
            <div className="code-service-section" data-testid="module-docs-tab">
              <div className="code-service-section-header">
                <div className="code-service-section-title-wrap">
                  <div className="code-service-section-title-row">
                    <h4 className="code-service-section-title">关联代码仓与契约文档跳转</h4>
                  </div>
                  <p className="code-service-section-desc">
                    基于 CodeBench 逻辑模块仓库目录与功能编码，快速穿透至契约参考文档、契约认领目录与架构拓扑视图。
                  </p>
                </div>
              </div>
              <div className="code-module-form-field-list" style={{ marginBottom: '1rem' }}>
                <div className="code-module-form-field">
                  <span className="code-module-form-field__label">关联代码仓 ID:</span>
                  <span className="code-module-form-field__val">{selectedModule.repo_id ?? '-'}</span>
                </div>
                <div className="code-module-form-field">
                  <span className="code-module-form-field__label">代码子目录:</span>
                  <span className="code-module-form-field__val code-font-mono">{selectedModule.subdirectory || '-'}</span>
                </div>
                <div className="code-module-form-field">
                  <span className="code-module-form-field__label">构建产物特征:</span>
                  <span className="code-module-form-field__val code-font-mono">{selectedModule.artifacts || '-'}</span>
                </div>
                <div className="code-module-form-field">
                  <span className="code-module-form-field__label">FD 需求/设计编码:</span>
                  <span className="code-module-form-field__val code-font-mono">{selectedModule.fd_code || '-'}</span>
                </div>
              </div>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.6rem' }}>
                <ModuleLink
                  to={`/proto-docs?search=${encodeURIComponent(selectedModule.code)}`}
                  className="code-btn code-btn--secondary code-btn--sm"
                >
                  查看 Proto 参考文档
                </ModuleLink>
                <ModuleLink
                  to={`/proto-catalog?search=${encodeURIComponent(selectedModule.code)}`}
                  className="code-btn code-btn--secondary code-btn--sm"
                >
                  查看契约目录
                </ModuleLink>
                <ModuleLink
                  to={`/topology?topo_focus=mod_${selectedModule.id}`}
                  className="code-btn code-btn--primary code-btn--sm"
                >
                  在全景拓扑中聚焦此模块
                </ModuleLink>
              </div>
            </div>
          )}

          {/* 下半部分（默认 Tab）：接口契约库模式 (CONTRACT_LIB) 显示契约定义与实现矩阵，普通模式显示双表格 */}
          {activeTab === 'services' && (isContractLib ? (
            <div className="code-service-section" data-testid="service-contracts-section">
              <div className="code-service-section-header">
                <div className="code-service-section-title-wrap">
                  <div className="code-service-section-title-row">
                    <h4 className="code-service-section-title">
                      多实现契约定义与实现矩阵 (CONTRACTS)
                    </h4>
                    <span className="code-badge code-badge--info" data-testid="contracts-count-badge">
                      {contracts.length} 个契约
                    </span>
                  </div>
                  <p className="code-service-section-desc">
                    当前模块作为接口契约库 (CONTRACT_LIB) 定义多实现 Service 契约。具体业务模块基于 impl_key 实现此契约，消费方通过 DISPATCH 动态分发调用。
                  </p>
                </div>

                {isAdmin && (
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--xs"
                    data-testid="add-contract-btn"
                    onClick={() => {
                      setContractForm({ service_name: '', impl_key_label: '', description: '' });
                      setContractMode('CLAIM');
                      setIsContractDrawerOpen(true);
                    }}
                  >
                    <Plus size={13} /> 登记多实现服务契约
                  </button>
                )}
              </div>

              <TableToolbar
                compact
                search={contractsTable.search}
                onSearchChange={contractsTable.setSearch}
                searchPlaceholder="搜索契约服务名、分支标识或说明..."
                totalCount={contractsTable.totalItems}
                filteredCount={contractsTable.filteredTotal}
                hasActiveFilter={contractsTable.hasActiveFilter}
                onReset={contractsTable.resetFilters}
              />

              {/* 服务契约列表 */}
              <div className="code-table-wrapper" style={{ marginBottom: '1.5rem' }}>
                <table className="code-table" data-testid="service-contracts-table">
                  <thead>
                    <tr>
                      <th style={{ width: '28%' }}>服务名称 (service_name)</th>
                      <th style={{ width: '22%' }}>分支标识说明 (impl_key_label)</th>
                      <th style={{ width: '15%' }}>实现分支数</th>
                      <th style={{ width: '15%' }}>DISPATCH 消费方</th>
                      <th style={{ width: '12%' }}>说明</th>
                      {isAdmin && <th style={{ width: '8%' }}>操作</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {loadingContracts ? (
                      <tr>
                        <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">
                          正在加载服务契约...
                        </td>
                      </tr>
                    ) : (
                      <>
                        {contractsTable.pageItems.map((ct) => {
                      const isSelected = String(ct.id) === String(selectedContract?.id);
                      const implCount = ct.impl_count ?? ct.implementations?.length ?? 0;
                      const consumerCount = ct.dispatch_consumer_count ?? ct.consumer_dependencies?.length ?? 0;
                      return (
                        <tr
                          key={ct.id}
                          onClick={() => setSelectedContractId(ct.id)}
                          style={{
                            cursor: 'pointer',
                            backgroundColor: isSelected ? 'var(--color-bg-active, rgba(59, 130, 246, 0.08))' : undefined,
                          }}
                        >
                          <td>
                            <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                              <FileCode size={14} style={{ color: 'var(--color-primary)' }} />
                              <span className="code-font-mono" style={{ fontWeight: 600, color: 'var(--color-primary)' }}>
                                {ct.service_name}
                              </span>
                            </div>
                          </td>
                          <td>
                            <span className="code-tag code-tag--muted">
                              {ct.impl_key_label || 'impl_key'}
                            </span>
                          </td>
                          <td>
                            <span className={`code-badge ${implCount > 0 ? 'code-badge--success' : 'code-badge--warning'}`}>
                              {implCount} 个实现分支
                            </span>
                          </td>
                          <td>
                            <span className={`code-badge ${consumerCount > 0 ? 'code-badge--info' : 'code-badge--muted'}`}>
                              {consumerCount} 个消费方
                            </span>
                          </td>
                          <td>{ct.description || '-'}</td>
                          {isAdmin && (
                            <td>
                              <button
                                type="button"
                                className="code-btn code-btn--danger code-btn--xs"
                                data-testid={`btn-delete-contract-${ct.id}`}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  void handleDeleteContract(ct.id);
                                }}
                              >
                                删除
                              </button>
                            </td>
                          )}
                        </tr>
                      );
                    })}
                    {contractsTable.pageItems.length === 0 && (
                      <tr>
                        <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">
                          {contracts.length === 0
                            ? '暂无登记的多实现服务契约，点击右上角【+ 登记多实现服务契约】添加'
                            : '当前筛选条件下无匹配的服务契约'}
                        </td>
                      </tr>
                    )}
                      </>
                    )}
                  </tbody>
                </table>
                <Pagination {...contractsTable.paginationProps} />
              </div>

              {/* 选中契约后的实现矩阵卡片 */}
              {selectedContract && (
                <div
                  className="code-module-form-section"
                  data-testid="selected-contract-details"
                  style={{ marginTop: '1rem', border: '1px solid var(--color-border-primary)', borderRadius: 'var(--radius-md)' }}
                >
                  <div
                    className="code-module-form-section-header"
                    style={{
                      padding: '0.75rem 1rem',
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: '0.75rem',
                    }}
                  >
                    <div className="code-module-form-section-title" style={{ fontSize: '0.9rem', fontWeight: 600 }}>
                      契约 [{selectedContract.service_name}] 实现与消费全景
                    </div>
                    {isAdmin && (
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        data-testid="btn-attach-exclusive-to-contract"
                        onClick={() => handleOpenAttachModal(selectedContract.id)}
                      >
                        <Plus size={12} /> 归入存量独占服务
                      </button>
                    )}
                  </div>

                  <div style={{ padding: '0 1rem 1rem 1rem' }}>
                    <h5 style={{ fontSize: '0.825rem', fontWeight: 600, marginBottom: '0.5rem', color: 'var(--color-text-secondary)' }}>
                      实现分支列表 (IMPLEMENTATIONS)
                    </h5>
                    <div className="code-table-wrapper">
                      <table className="code-table" data-testid="impl-matrix-table">
                        <thead>
                          <tr>
                            <th style={{ width: '16%' }}>实现标识 (impl_key)</th>
                            <th style={{ width: '24%' }}>运行期发布服务名 (Published)</th>
                            <th style={{ width: '22%' }}>实现模块 (Module)</th>
                            <th style={{ width: '20%' }}>所属标准架构进程</th>
                            <th style={{ width: '10%' }}>负责人</th>
                            <th style={{ width: '8%' }}>状态</th>
                          </tr>
                        </thead>
                        <tbody>
                          {(effectiveContractDetail?.implementations ?? []).map((impl) => {
                            const isDetailRow = 'module_id' in impl && 'module_name' in impl && !('module' in impl && impl.module);
                            const rowKey = String('service_id' in impl ? impl.service_id : impl.id);
                            const publishedName = impl.service_name || selectedContract.service_name;
                            const isCustomName = Boolean(impl.is_custom_service_name || publishedName !== selectedContract.service_name);
                            const implModId = isDetailRow ? String(impl.module_id) : (impl as ModuleService).module?.id;
                            const implModName = isDetailRow ? impl.module_name : (impl as ModuleService).module?.name;
                            const implModCode = isDetailRow ? impl.module_code : (impl as ModuleService).module?.code;
                            const archProcName = isDetailRow
                              ? impl.arch_process_name
                              : ((impl as ModuleService).module?.arch_process?.name || (impl as ModuleService).module?.process?.name);
                            const ownerName = isDetailRow
                              ? impl.owner
                              : (impl as ModuleService).module?.owner_name;
                            return (
                              <tr key={rowKey}>
                                <td>
                                  <span className="code-tag code-tag--primary code-font-mono">
                                    {impl.impl_key || '-'}
                                  </span>
                                </td>
                                <td>
                                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                                    <span className="code-font-mono code-text-xs" style={{ fontWeight: 600 }}>
                                      {publishedName}
                                    </span>
                                    <span className={`code-badge ${isCustomName ? 'code-badge--info' : 'code-badge--muted'}`}>
                                      {isCustomName ? '自定义' : '共享契约名'}
                                    </span>
                                  </div>
                                </td>
                                <td>
                                  {implModId && implModName ? (
                                    <button
                                      type="button"
                                      className="code-module-link-chip"
                                      onClick={() => onSelectModule(implModId)}
                                      title={`点击聚焦模块 ${implModName}`}
                                    >
                                      <Cpu size={12} />
                                      <span>{implModName}</span>
                                      <span className="code-font-mono code-text-xs">({implModCode})</span>
                                    </button>
                                  ) : (
                                    '-'
                                  )}
                                </td>
                                <td>
                                  {archProcName ? (
                                    <span className="code-process-link">
                                      <Server size={12} />
                                      {archProcName}
                                    </span>
                                  ) : (
                                    <span className="code-color-muted code-text-xs">未绑定架构进程</span>
                                  )}
                                </td>
                                <td>{ownerName || '平台管理员'}</td>
                                <td>
                                  <span className="code-badge code-badge--success">ACTIVE</span>
                                </td>
                              </tr>
                            );
                          })}
                          {(!effectiveContractDetail?.implementations || effectiveContractDetail.implementations.length === 0) && (
                            <tr>
                              <td colSpan={6} className="code-table-empty">
                                暂无业务模块实现该契约分支。业务模块可在其对外供给服务中声明此契约实现。
                              </td>
                            </tr>
                          )}
                        </tbody>
                      </table>
                    </div>

                    <h5 style={{ fontSize: '0.825rem', fontWeight: 600, marginTop: '1.25rem', marginBottom: '0.5rem', color: 'var(--color-text-secondary)' }}>
                      消费此契约的 FM 列表 (DISPATCH CONSUMERS)
                    </h5>
                    <div className="code-table-wrapper">
                      <table className="code-table" data-testid="dispatch-consumers-table">
                        <thead>
                          <tr>
                            <th style={{ width: '35%' }}>消费模块 (Consumer FM)</th>
                            <th style={{ width: '25%' }}>依赖模式</th>
                            <th style={{ width: '40%' }}>进程 / 说明</th>
                          </tr>
                        </thead>
                        <tbody>
                          {(effectiveContractDetail?.dispatch_consumers ?? []).map((dc) => (
                            <tr key={String(dc.dependency_id)}>
                              <td>
                                <button
                                  type="button"
                                  className="code-module-link-chip"
                                  onClick={() => onSelectModule(String(dc.module_id))}
                                  title={`点击聚焦消费模块 ${dc.module_name}`}
                                >
                                  <Cpu size={12} />
                                  <span>{dc.module_name}</span>
                                  <span className="code-font-mono code-text-xs">({dc.module_code})</span>
                                </button>
                              </td>
                              <td>
                                <span className="code-badge code-badge--info">DISPATCH 动态分发</span>
                              </td>
                              <td>{dc.arch_process_name || dc.subsystem_name || '-'}</td>
                            </tr>
                          ))}
                          {(!effectiveContractDetail?.dispatch_consumers || effectiveContractDetail.dispatch_consumers.length === 0) &&
                            (effectiveContractDetail?.consumer_dependencies ?? []).map((dep) => {
                              const cMod = dep.module;
                              return (
                                <tr key={dep.id}>
                                  <td>
                                    {cMod ? (
                                      <button
                                        type="button"
                                        className="code-module-link-chip"
                                        onClick={() => onSelectModule(cMod.id)}
                                        title={`点击聚焦消费模块 ${cMod.name}`}
                                      >
                                        <Cpu size={12} />
                                        <span>{cMod.name}</span>
                                        <span className="code-font-mono code-text-xs">({cMod.code})</span>
                                      </button>
                                    ) : (
                                      '-'
                                    )}
                                  </td>
                                  <td>
                                    <span className="code-badge code-badge--info">DISPATCH 动态分发</span>
                                  </td>
                                  <td>{dep.description || '-'}</td>
                                </tr>
                              );
                            })}
                          {(!effectiveContractDetail?.dispatch_consumers || effectiveContractDetail.dispatch_consumers.length === 0) &&
                            (!effectiveContractDetail?.consumer_dependencies || effectiveContractDetail.consumer_dependencies.length === 0) && (
                              <tr>
                                <td colSpan={3} className="code-table-empty">
                                  暂无业务模块声明对此契约的 DISPATCH 依赖
                                </td>
                              </tr>
                            )}
                        </tbody>
                      </table>
                    </div>
                  </div>
                </div>
              )}
            </div>
          ) : (
            <>
              {/* 上表格：对外供给服务列表 (PROVIDE Services) */}
          <div className="code-service-section">
            <div className="code-service-section-header">
              <div className="code-service-section-title-wrap">
                <div className="code-service-section-title-row">
                  <h4 className="code-service-section-title">
                    对外供给服务列表 (PROVIDE)
                  </h4>
                  <span className="code-badge code-badge--success">{services.length} 个服务</span>
                </div>
                <p className="code-service-section-desc">
                  当前模块作为服务端向外界暴露提供的 Service 服务契约，全平台 service_name 保持全局唯一
                </p>
              </div>

              {isAdmin && (
                <button
                  type="button"
                  className="code-btn code-btn--primary code-btn--xs"
                  onClick={() => {
                    setProvideForm({
                      service_name: '',
                      impl_key: '',
                      published_service_name: '',
                      diff_ignore_paths: '',
                      is_noise_service: false,
                      description: '',
                    });
                    setIsProvideDrawerOpen(true);
                  }}
                >
                  <Plus size={13} /> 声明供给服务
                </button>
              )}
            </div>

            <TableToolbar
              compact
              search={provideTable.search}
              onSearchChange={provideTable.setSearch}
              searchPlaceholder="搜索供给服务名、契约分支或消费方..."
              filters={[
                {
                  key: 'kind',
                  ariaLabel: '按服务类型筛选',
                  value: provideTable.filters.kind,
                  onChange: (val) => provideTable.setFilter('kind', val),
                  options: [
                    { value: 'ALL', label: '全部供给服务' },
                    { value: 'MULTI_IMPL', label: '仅多实现契约' },
                    { value: 'NOISE', label: '仅噪音忽略服务' },
                  ],
                },
              ]}
              totalCount={provideTable.totalItems}
              filteredCount={provideTable.filteredTotal}
              hasActiveFilter={provideTable.hasActiveFilter}
              onReset={provideTable.resetFilters}
            />

            <div className="code-table-wrapper">
              <table className="code-table">
                <thead>
                  <tr>
                    <th style={{ width: '28%' }}>服务名称 (service_name)</th>
                    <th style={{ width: '32%' }}>默认 Diff 忽略字段路径 (diff_ignore_paths)</th>
                    <th style={{ width: '15%' }}>服务消费方 (Consumers)</th>
                    <th style={{ width: '15%' }}>说明</th>
                    {isAdmin && <th style={{ width: '10%' }}>操作</th>}
                  </tr>
                </thead>
                <tbody>
                  {provideTable.pageItems.map((svc) => {
                    const schemaSearchName = svc.proto_service_name || svc.contract_service_name || svc.service_name;
                    const isContractImpl = Boolean(svc.contract_id);
                    const hasCustomAlias =
                      Boolean(svc.is_custom_service_name) ||
                      (Boolean(svc.contract_service_name) && svc.contract_service_name !== svc.service_name);
                    return (
                    <tr key={svc.id}>
                      <td>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', alignItems: 'flex-start' }}>
                          <ModuleLink
                            to={`/schemas?active_only=true&search=${encodeURIComponent(schemaSearchName)}`}
                            className="code-font-mono code-color-primary code-service-contract-link"
                            style={{ fontWeight: 600 }}
                            data-testid={`link-service-${svc.id}`}
                            title="前往 Proto 契约工作台查阅并配置字段树"
                          >
                            {svc.service_name}
                          </ModuleLink>
                          {svc.is_noise_service && (
                            <span
                              className="code-badge code-badge--warning"
                              data-testid={`badge-service-noise-${svc.id}`}
                              title="已标记为低关注/噪音服务：录制默认源头丢弃，调用链分析默认隐藏"
                            >
                              🔇 噪音/忽略
                            </span>
                          )}
                          {(svc.auto_claimed || svc.claim_locked) && (
                            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', alignItems: 'center' }}>
                              {svc.auto_claimed && (
                                <span
                                  className="code-badge code-badge--success"
                                  data-testid={`badge-service-auto-claimed-${svc.id}`}
                                  title="Enroll 期间由高置信归属线索自动认领 (ADR-38)"
                                >
                                  自动认领
                                </span>
                              )}
                              {svc.claim_locked && (
                                <span
                                  className="code-badge code-badge--secondary"
                                  data-testid={`badge-service-claim-locked-${svc.id}`}
                                  title="已人工锁定归属决策，不会再被自动认领覆盖"
                                >
                                  人工锁定
                                </span>
                              )}
                            </div>
                          )}
                          {isContractImpl && (
                            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', alignItems: 'center' }}>
                              <span
                                className="code-badge code-badge--info"
                                data-testid={`badge-service-impl-${svc.id}`}
                              >
                                契约实现: {svc.impl_key || '-'}
                              </span>
                              <span
                                className={`code-badge ${hasCustomAlias ? 'code-badge--primary' : 'code-badge--secondary'}`}
                                data-testid={`badge-service-name-mode-${svc.id}`}
                              >
                                {hasCustomAlias ? '自定义发布名' : '共享契约名'}
                              </span>
                              {svc.contract_service_name && (
                                <span
                                  className="code-tag code-tag--muted code-font-mono"
                                  data-testid={`tag-lib-contract-${svc.id}`}
                                  title={`归属多实现契约 [${svc.contract_service_name}]`}
                                >
                                  LIB: {svc.contract_service_name}
                                </span>
                              )}
                            </div>
                          )}
                        </div>
                      </td>
                      <td>
                        {editingServiceId === svc.id ? (
                          <div className="code-ignore-path-edit-inline">
                            <input
                              type="text"
                              className="code-input code-input--sm"
                              value={ignorePathInput}
                              onChange={(e) => setIgnorePathInput(e.target.value)}
                              placeholder="逗号分隔，如 header.timestamp, items[*].id"
                            />
                            <button
                              type="button"
                              className="code-btn code-btn--primary code-btn--xs"
                              onClick={() => void handleSavePaths(svc.id)}
                            >
                              保存
                            </button>
                            <button
                              type="button"
                              className="code-btn code-btn--secondary code-btn--xs"
                              onClick={() => setEditingServiceId(null)}
                            >
                              取消
                            </button>
                          </div>
                        ) : (
                          <div className="code-ignore-path-chips">
                            {(svc.diff_ignore_paths ?? []).map((path, idx) => (
                              <span key={idx} className="code-tag code-tag--muted code-font-mono">
                                {path}
                              </span>
                            ))}
                            {(!svc.diff_ignore_paths || svc.diff_ignore_paths.length === 0) && (
                              <span className="code-color-muted code-text-xs">无</span>
                            )}
                            {isAdmin && (
                              <button
                                type="button"
                                className="code-btn-text code-text-xs"
                                onClick={() => handleStartEditPaths(svc)}
                                title="编辑 Diff 忽略路径"
                              >
                                ✎
                              </button>
                            )}
                          </div>
                        )}
                      </td>
                      <td>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', alignItems: 'flex-start' }}>
                          <span
                            className={`code-badge ${(svc.downstream_count || 0) > 0 ? 'code-badge--warning' : 'code-badge--info'}`}
                            data-testid={`badge-downstream-${svc.id}`}
                          >
                            {svc.downstream_count || 0} 个消费方
                          </span>
                          {svc.downstream_consumers && svc.downstream_consumers.length > 0 ? (
                            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', maxWidth: '260px' }}>
                              {svc.downstream_consumers.map((c) => (
                                <button
                                  key={c.module_id}
                                  type="button"
                                  className="code-module-link-chip"
                                  style={{ fontSize: '11px', padding: '2px 6px' }}
                                  onClick={() => onSelectModule(String(c.module_id))}
                                  title={`点击在架构树中聚焦此消费模块：${c.module_name}${c.subsystem_name ? ` (${c.subsystem_name})` : ''}`}
                                >
                                  <Cpu size={11} />
                                  <span>{c.module_name}</span>
                                  {c.subsystem_name && (
                                    <span className="code-color-muted code-text-xs">[{c.subsystem_name}]</span>
                                  )}
                                </button>
                              ))}
                            </div>
                          ) : svc.downstream_modules && svc.downstream_modules.length > 0 ? (
                            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', maxWidth: '260px' }}>
                              {svc.downstream_modules.map((modName, idx) => (
                                <span
                                  key={idx}
                                  className="code-tag code-tag--muted code-font-mono"
                                  style={{ fontSize: '11px' }}
                                  title={`服务消费方: ${modName}`}
                                >
                                  {modName}
                                </span>
                              ))}
                            </div>
                          ) : null}
                        </div>
                      </td>
                      <td>{svc.description || '-'}</td>
                      {isAdmin && (
                        <td>
                          <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                            {!svc.contract_id && allContracts.length > 0 && (
                              <button
                                type="button"
                                className="code-btn code-btn--secondary code-btn--xs"
                                data-testid={`btn-attach-service-${svc.id}`}
                                title="将该存量独占服务归入多实现接口契约库"
                                onClick={() => handleOpenAttachModal(undefined, String(svc.id))}
                              >
                                归入契约
                              </button>
                            )}
                            {onToggleServiceNoise && (
                              <button
                                type="button"
                                className="code-btn code-btn--secondary code-btn--xs"
                                data-testid={`btn-toggle-noise-${svc.id}`}
                                title={
                                  svc.is_noise_service
                                    ? '取消低关注/噪音服务标记'
                                    : '标记为低关注/噪音服务（录制默认源头丢弃，调用链分析默认隐藏）'
                                }
                                onClick={() => void onToggleServiceNoise(svc)}
                              >
                                {svc.is_noise_service ? '取消噪音' : '设为噪音'}
                              </button>
                            )}
                            <button
                              type="button"
                              className={`code-btn code-btn--xs ${(svc.downstream_count || 0) > 0 ? 'code-btn--secondary' : 'code-btn--danger'}`}
                              title={
                                (svc.downstream_count || 0) > 0
                                  ? `正被 ${svc.downstream_count} 个模块依赖消费，点击查看消费详情与解除指引`
                                  : `删除对外服务契约 [${svc.service_name}]`
                              }
                              data-testid={`btn-delete-service-${svc.id}`}
                              onClick={() => handleDeleteServiceClick(svc)}
                            >
                              {(svc.downstream_count || 0) > 0 ? (
                                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                  <AlertTriangle size={12} style={{ color: 'var(--color-warning)' }} />
                                  删除
                                </span>
                              ) : (
                                '删除'
                              )}
                            </button>
                          </div>
                        </td>
                      )}
                    </tr>
                    );
                  })}
                  {provideTable.pageItems.length === 0 && (
                    <tr>
                      <td colSpan={isAdmin ? 5 : 4} className="code-table-empty">
                        {services.length === 0
                          ? '暂无对外供给服务契约，点击右上角【+ 声明供给服务】添加'
                          : '当前筛选条件下无匹配的供给服务'}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
              <Pagination {...provideTable.paginationProps} />
            </div>
          </div>

          {/* 下表格：所需依赖服务列表 (DEPEND Services) */}
          <div className="code-service-section">
            <div className="code-service-section-header">
              <div className="code-service-section-title-wrap">
                <div className="code-service-section-title-row">
                  <h4 className="code-service-section-title">
                    所需依赖服务列表 (DEPEND)
                  </h4>
                  <span className="code-badge code-badge--info">{dependencies.length} 个依赖</span>
                </div>
                <p className="code-service-section-desc">
                  当前模块运行所依赖的 Service 服务契约（支持平台内已有模块供给服务或外部第三方系统）
                </p>
              </div>

              {isAdmin && (
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--xs"
                  onClick={() => {
                    setDependType('INTERNAL');
                    setDependForm({
                      service_id: '',
                      contract_id: '',
                      depend_mode: 'DISPATCH',
                      external_system: '',
                      external_service: '',
                      description: '',
                    });
                    setIsDependDrawerOpen(true);
                  }}
                >
                  <Plus size={13} /> 添加服务依赖
                </button>
              )}
            </div>

            <TableToolbar
              compact
              search={dependTable.search}
              onSearchChange={dependTable.setSearch}
              searchPlaceholder="搜索依赖服务、供给模块或子系统..."
              filters={[
                {
                  key: 'kind',
                  ariaLabel: '按依赖来源筛选',
                  value: dependTable.filters.kind,
                  onChange: (val) => dependTable.setFilter('kind', val),
                  options: [
                    { value: 'ALL', label: '全部依赖' },
                    { value: 'INTERNAL', label: '内部模块供给' },
                    { value: 'DISPATCH', label: 'DISPATCH 契约分发' },
                    { value: 'EXTERNAL', label: '外部第三方系统' },
                  ],
                },
              ]}
              totalCount={dependTable.totalItems}
              filteredCount={dependTable.filteredTotal}
              hasActiveFilter={dependTable.hasActiveFilter}
              onReset={dependTable.resetFilters}
            />

            <div className="code-table-wrapper">
              <table className="code-table">
                <thead>
                  <tr>
                    <th style={{ width: '26%' }}>依赖服务名称</th>
                    <th style={{ width: '22%' }}>供给方来源 (Provider FM / 外部系统)</th>
                    <th style={{ width: '18%' }}>所属子系统</th>
                    <th style={{ width: '16%' }}>供给方承载进程</th>
                    <th style={{ width: '10%' }}>说明</th>
                    {isAdmin && <th style={{ width: '8%' }}>操作</th>}
                  </tr>
                </thead>
                <tbody>
                  {dependTable.pageItems.map((dep) => {
                    const isContractDispatch = Boolean(dep.contract_id && (dep.contract || !dep.service_id));
                    const svcName = dep.is_external
                      ? dep.external_service
                      : isContractDispatch
                      ? dep.contract?.service_name || dep.contract_id
                      : dep.service?.service_name || dep.service_id;
                    const providerMod = isContractDispatch ? dep.contract?.definer_module : dep.provider_module;
                    const providerSubsystemName = dep.is_external
                      ? `外部第三方 (${dep.external_system})`
                      : isContractDispatch
                      ? providerMod?.subsystem?.name || '多实现契约分发'
                      : providerMod?.subsystem?.name || '-';
                    const archProc = providerMod?.arch_process;
                    const proc = archProc || providerMod?.process;
                    const procPort = archProc
                      ? archProc.default_listen_port
                      : proc && 'listen_port' in proc
                      ? proc.listen_port
                      : 0;

                    return (
                      <tr key={dep.id}>
                        <td>
                          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', alignItems: 'center' }}>
                            <span className="code-font-mono code-color-primary" style={{ fontWeight: 600 }}>
                              {svcName}
                            </span>
                            {isContractDispatch && (
                              <span
                                className="code-badge code-badge--primary"
                                data-testid={`badge-dispatch-dep-${dep.id}`}
                                title="泛化契约 DISPATCH 依赖：按运行期调用头动态路由至具体实现模块"
                              >
                                DISPATCH
                              </span>
                            )}
                          </div>
                        </td>
                        <td>
                          {dep.is_external ? (
                            <span className="code-badge code-badge--warning">
                              <Globe size={11} style={{ marginRight: '0.25rem' }} />
                              外部系统: {dep.external_system}
                            </span>
                          ) : providerMod ? (
                            <button
                              type="button"
                              className="code-module-link-chip"
                              onClick={() => onSelectModule(providerMod.id)}
                              title={
                                isContractDispatch
                                  ? '点击在架构树中聚焦定义此契约的 CONTRACT_LIB 模块'
                                  : '点击在架构树中聚焦此供给模块'
                              }
                            >
                              <Cpu size={12} />
                              <span>{providerMod.name}</span>
                              <span className="code-font-mono code-text-xs">({providerMod.code})</span>
                              {isContractDispatch && (
                                <span className="code-badge code-badge--info" style={{ fontSize: '10px', marginLeft: '2px' }}>
                                  契约库
                                </span>
                              )}
                            </button>
                          ) : isContractDispatch ? (
                            <span className="code-badge code-badge--info">多实现契约分发</span>
                          ) : (
                            <span className="code-color-muted">未知模块</span>
                          )}
                        </td>
                        <td>{providerSubsystemName}</td>
                        <td>
                          {dep.is_external ? (
                            <span className="code-color-muted code-text-xs">外部环境自理</span>
                          ) : isContractDispatch ? (
                            <span className="code-color-muted code-text-xs">按实现动态路由</span>
                          ) : proc ? (
                            <span
                              className="code-process-link"
                              onClick={() => {
                                if (archProc && onViewArchProcess) {
                                  onViewArchProcess(archProc.id);
                                } else if (onViewProcess && 'id' in proc && proc.id) {
                                  onViewProcess(String(proc.id));
                                }
                              }}
                              title={
                                archProc && onViewArchProcess
                                  ? '在物理进程树中定位此架构进程'
                                  : onViewProcess
                                  ? '在物理架构树中定位此承载进程'
                                  : undefined
                              }
                            >
                              <Server size={13} />
                              {proc.name} {procPort > 0 ? `(Port: ${procPort})` : '(纯客户端)'}
                            </span>
                          ) : (
                            <span className="code-color-muted code-text-xs">未装配进程</span>
                          )}
                        </td>
                        <td>{dep.description || '-'}</td>
                        {isAdmin && (
                          <td>
                            <button
                              type="button"
                              className="code-btn code-btn--danger code-btn--xs"
                              onClick={() => {
                                void onDeleteDependency(dep.id);
                              }}
                            >
                              解除
                            </button>
                          </td>
                        )}
                      </tr>
                    );
                  })}
                  {dependTable.pageItems.length === 0 && (
                    <tr>
                      <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">
                        {dependencies.length === 0
                          ? '当前模块暂未声明任何服务依赖，点击右上角【+ 添加服务依赖】声明链路'
                          : '当前筛选条件下无匹配的服务依赖'}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
              <Pagination {...dependTable.paginationProps} />
            </div>
          </div>
          </>
          ))}
        </div>
      ) : (
        <div
          className="code-empty-pane code-p-lg"
          style={{
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            justifyContent: 'center',
            minHeight: '320px',
            gap: '0.75rem',
            textAlign: 'center',
          }}
        >
          {currentGroup ? (
            <>
              <Layers size={36} style={{ color: 'var(--color-primary)', opacity: 0.8 }} />
              <h3 style={{ fontSize: '1.125rem', fontWeight: 600, color: 'var(--color-text-primary)', margin: 0 }}>
                {currentGroup.name}
              </h3>
              <p
                style={{
                  color: 'var(--color-text-secondary)',
                  fontSize: '0.875rem',
                  maxWidth: '420px',
                  margin: 0,
                  lineHeight: 1.5,
                }}
              >
                {modules && modules.length > 0
                  ? '请在左侧架构元素树中选择具体功能模块以查看或编辑其服务契约与进程绑定。'
                  : '当前功能组下暂无功能模块，请前往平台工作台 (code-bench) 维护逻辑架构。'}
              </p>
            </>
          ) : (
            <>
              <Cpu size={36} style={{ color: 'var(--color-text-muted)', opacity: 0.6 }} />
              <h4 style={{ fontSize: '1rem', fontWeight: 600, color: 'var(--color-text-primary)', margin: 0 }}>
                未选择功能模块
              </h4>
              <p style={{ color: 'var(--color-text-secondary)', fontSize: '0.875rem', margin: 0 }}>
                请在左侧架构元素树中选择子系统、功能组或功能模块
              </p>
            </>
          )}
        </div>
      )}

      {/* ─────────────────────────────────────────────────────────────
          1. 声明供给服务 Drawer
          ───────────────────────────────────────────────────────────── */}
      <Drawer
        open={isProvideDrawerOpen}
        onClose={() => setIsProvideDrawerOpen(false)}
        title={`声明对外供给服务 [${selectedModule?.name || ''}]`}
        subtitle="当前模块作为服务端对外暴露 Service 契约（遵循 A-05 全局唯一供给原则）"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setIsProvideDrawerOpen(false)}
              disabled={provideSubmitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleSubmitProvide()}
              disabled={
                provideSubmitting ||
                !provideForm.service_name.trim() ||
                provideServiceNameTooLong ||
                (Boolean(matchedContract) && !provideForm.impl_key.trim()) ||
                (provideMode === 'CLAIM' && selectedClaimableItem?.is_claimed && !matchedContract)
              }
            >
              {provideSubmitting ? '保存中...' : '确认声明'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <ProtoServiceSelectorField
            intent="PROVIDE"
            mode={provideMode}
            onModeChange={setProvideMode}
            serviceName={provideForm.service_name}
            onServiceNameChange={(name) =>
              setProvideForm({ ...provideForm, service_name: name, published_service_name: '' })
            }
            claimableServices={claimableServices}
            loadingClaimable={loadingClaimable}
            allContracts={allContracts}
            testIdPrefix="provide"
          />

          {!matchedContract && (
            <div className="code-form-item" data-testid="exclusive-service-name-helper">
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <span
                  className={`code-text-xs code-font-mono ${
                    provideServiceNameTooLong ? 'code-color-danger' : 'code-color-muted'
                  }`}
                  data-testid="provide-service-name-bytes"
                >
                  运行期服务名长度: {provideServiceNameBytes} / {MAX_RUNTIME_SERVICE_NAME_BYTES} B
                </span>
                {provideForm.service_name.trim() && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    data-testid="btn-default-exclusive-instance-name"
                    onClick={() => {
                      const parsed = parseRuntimeServiceName(provideForm.service_name);
                      const shortName = parsed.shortServiceName || provideForm.service_name.trim();
                      setProvideForm({
                        ...provideForm,
                        service_name: `${shortName}-${shortName}`,
                      });
                    }}
                  >
                    生成默认实例名 ({(() => {
                      const parsed = parseRuntimeServiceName(provideForm.service_name);
                      const shortName = parsed.shortServiceName || provideForm.service_name.trim();
                      return `${shortName}-${shortName}`;
                    })()})
                  </button>
                )}
              </div>
              {provideServiceNameTooLong && (
                <span className="code-form-help code-color-danger" data-testid="provide-service-name-byte-error">
                  运行期服务名超出 CROS/CSG 63 字节上限，请缩短实例名或省略包前缀。
                </span>
              )}
            </div>
          )}

          {matchedContract && (
            <div
              className="code-alert code-alert--info"
              data-testid="contract-impl-banner"
              style={{
                padding: '0.75rem',
                borderRadius: 'var(--radius-md)',
                backgroundColor: 'rgba(59, 130, 246, 0.08)',
                border: '1px solid var(--color-primary)',
                color: 'var(--color-primary)',
                marginBottom: '1rem',
                fontSize: '0.85rem',
                display: 'flex',
                alignItems: 'center',
                gap: '0.5rem',
              }}
            >
              <FileCode size={16} />
              <div>
                该服务属于接口契约库 <strong>[{matchedContract.definer_module?.name || '契约库'}]</strong> 定义的多实现契约，请录入本模块的分支标识 (impl_key)，并按需指定运行期发布服务名。
              </div>
            </div>
          )}

          {matchedContract && (
            <div className="code-form-item" data-testid="impl-key-form-item">
              <label className="code-form-label">
                实现分支标识 (impl_key) *:
                {matchedContract.impl_key_label && (
                  <span className="code-color-muted code-text-xs" style={{ marginLeft: '0.5rem' }}>
                    ({matchedContract.impl_key_label})
                  </span>
                )}
              </label>
              <input
                type="text"
                className="code-input"
                data-testid="provide-impl-key-input"
                value={provideForm.impl_key}
                onChange={(e) => setProvideForm({ ...provideForm, impl_key: e.target.value })}
                placeholder="如 DH, HK, subaccount, standard 等"
              />
              <span className="code-form-help">
                多实现契约的分支唯一标识符，同一契约下唯一。
              </span>
            </div>
          )}

          {matchedContract && (
            <div className="code-form-item" data-testid="published-service-name-form-item">
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <label className="code-form-label" style={{ marginBottom: 0 }}>
                  运行期发布服务名 (service_name，可选):
                </label>
                <div style={{ display: 'flex', gap: '6px', alignItems: 'center', flexWrap: 'wrap' }}>
                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '0.75rem', cursor: 'pointer' }}>
                    <input
                      type="checkbox"
                      checked={includeProtoPackage}
                      data-testid="provide-include-package-checkbox"
                      onChange={(e) => setIncludeProtoPackage(e.target.checked)}
                    />
                    <span>包含 package 前缀</span>
                  </label>
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    data-testid="btn-use-contract-service-name"
                    onClick={() =>
                      setProvideForm({ ...provideForm, published_service_name: matchedContract.service_name })
                    }
                  >
                    沿用契约名 ({matchedContract.service_name})
                  </button>
                  {provideForm.impl_key.trim() && (
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--xs"
                      data-testid="btn-suggest-published-name"
                      onClick={() =>
                        setProvideForm({
                          ...provideForm,
                          published_service_name: buildSuggestedPublishedName(
                            matchedContract.service_name,
                            provideForm.impl_key,
                            includeProtoPackage
                          ),
                        })
                      }
                    >
                      生成建议名 (
                      {buildSuggestedPublishedName(matchedContract.service_name, provideForm.impl_key, includeProtoPackage)})
                    </button>
                  )}
                </div>
              </div>
              <input
                type="text"
                className="code-input code-font-mono"
                data-testid="provide-published-service-name-input"
                value={provideForm.published_service_name}
                onChange={(e) => setProvideForm({ ...provideForm, published_service_name: e.target.value })}
                placeholder={`留空则共享契约名 (${matchedContract.service_name})；或填如 ${buildSuggestedPublishedName(
                  matchedContract.service_name,
                  provideForm.impl_key.trim() || 'DH',
                  includeProtoPackage
                )}`}
              />
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <span className="code-form-help">
                  默认推荐短名 <code>&lt;ServiceName&gt;-&lt;ImplKey&gt;</code> 以满足 CSG 63B 限制（ADR-34）。若填写独立发布名，平台将复用 LIB 契约{' '}
                  <code>{matchedContract.service_name}</code> 的解码模型，并豁免同进程 A-09 互斥校验；若留空则沿用契约名（受 A-09 约束）。
                </span>
                <span
                  className={`code-text-xs code-font-mono ${
                    provideServiceNameTooLong ? 'code-color-danger' : 'code-color-muted'
                  }`}
                  data-testid="provide-service-name-bytes"
                >
                  {provideServiceNameBytes} / {MAX_RUNTIME_SERVICE_NAME_BYTES} B
                </span>
              </div>
              {provideServiceNameTooLong && (
                <span className="code-form-help code-color-danger" data-testid="provide-service-name-byte-error">
                  运行期发布服务名超出 63 字节上限，请取消 package 前缀或缩短实现标识。
                </span>
              )}
            </div>
          )}

          <div className="code-form-item">
            <label className="code-form-label">默认 Diff 忽略字段路径:</label>
            <input
              type="text"
              className="code-input"
              value={provideForm.diff_ignore_paths}
              onChange={(e) => setProvideForm({ ...provideForm, diff_ignore_paths: e.target.value })}
              placeholder="逗号分隔，如 header.timestamp, trace_id, meta[*].token"
            />
            <span className="code-form-help">在调用双跑一致性比对时，该服务将默认忽略比对上述字段路径</span>
          </div>

          <div className="code-form-item">
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', cursor: 'pointer', fontSize: '0.85rem' }}>
              <input
                type="checkbox"
                checked={provideForm.is_noise_service}
                onChange={(e) => setProvideForm({ ...provideForm, is_noise_service: e.target.checked })}
                data-testid="provide-is-noise-checkbox"
              />
              <span>标记为低关注/噪音服务（录制默认源头丢弃，调用链分析默认隐藏）</span>
            </label>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">服务说明 / 接口职能:</label>
            <textarea
              className="code-input"
              rows={3}
              value={provideForm.description}
              onChange={(e) => setProvideForm({ ...provideForm, description: e.target.value })}
              placeholder="说明此服务的核心职责与业务范畴..."
            />
          </div>
        </div>
      </Drawer>

      {/* ─────────────────────────────────────────────────────────────
          2. 添加服务依赖 Drawer
          ───────────────────────────────────────────────────────────── */}
      <Drawer
        open={isDependDrawerOpen}
        onClose={() => setIsDependDrawerOpen(false)}
        title={`添加服务依赖 [${selectedModule?.name || ''}]`}
        subtitle="声明当前功能模块在业务链路中需要调用或依赖的 Service 服务契约"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setIsDependDrawerOpen(false)}
              disabled={dependSubmitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleSubmitDepend()}
              disabled={
                dependSubmitting ||
                (dependType === 'INTERNAL' && !dependForm.service_id) ||
                (dependType === 'EXTERNAL' &&
                  (!dependForm.external_system.trim() || !dependForm.external_service.trim()))
              }
            >
              {dependSubmitting ? '保存中...' : '确认添加依赖'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          {/* 依赖类型选择 Tab */}
          <div className="code-form-item">
            <label className="code-form-label">依赖服务来源类型 *:</label>
            <div className="code-type-selector-tabs">
              <button
                type="button"
                className={`code-type-selector-tab ${dependType === 'INTERNAL' ? 'code-type-selector-tab--active' : ''}`}
                onClick={() => setDependType('INTERNAL')}
              >
                <Cpu size={14} style={{ marginRight: '0.35rem' }} />
                平台内部已有 FM 服务
              </button>
              <button
                type="button"
                className={`code-type-selector-tab ${dependType === 'EXTERNAL' ? 'code-type-selector-tab--active' : ''}`}
                onClick={() => setDependType('EXTERNAL')}
              >
                <Globe size={14} style={{ marginRight: '0.35rem' }} />
                外部第三方系统服务
              </button>
            </div>
          </div>

          {dependType === 'INTERNAL' ? (
            <div className="code-form-item">
              <label className="code-form-label">选择目标服务 (从平台可用服务中选择) *:</label>
              {loadingAvailable ? (
                <div className="code-color-muted code-text-sm">正在加载全平台可用服务...</div>
              ) : (
                <select
                  className="code-select"
                  value={dependForm.service_id}
                  onChange={(e) => setDependForm({ ...dependForm, service_id: e.target.value })}
                >
                  <option value="">-- 请选择被依赖的目标 Service --</option>
                  {availableServices.map((item) => (
                    <option key={item.service_id} value={item.service_id}>
                      {item.service_name}
                      {item.impl_key ? ` [分支: ${item.impl_key}]` : ''}
                      {item.is_multi_impl ? ' [多实现契约]' : ''}
                      {' '}(供给方: {item.module_name} [{item.module_code}] / 子系统: {item.subsystem_name})
                    </option>
                  ))}
                </select>
              )}
              {selectedAvailableService?.contract_id && (
                <div className="code-form-item" data-testid="depend-mode-selector" style={{ marginTop: '0.75rem' }}>
                  <label className="code-form-label">多实现契约依赖模式 *:</label>
                  <div className="code-type-selector-tabs">
                    <button
                      type="button"
                      className={`code-type-selector-tab ${dependForm.depend_mode === 'DISPATCH' ? 'code-type-selector-tab--active' : ''}`}
                      onClick={() => setDependForm({ ...dependForm, depend_mode: 'DISPATCH' })}
                    >
                      DISPATCH 动态分发 (推荐)
                    </button>
                    <button
                      type="button"
                      className={`code-type-selector-tab ${dependForm.depend_mode === 'SPECIFIC' ? 'code-type-selector-tab--active' : ''}`}
                      onClick={() => setDependForm({ ...dependForm, depend_mode: 'SPECIFIC' })}
                    >
                      SPECIFIC 固定具体 FM
                    </button>
                  </div>
                  <span className="code-form-help">
                    DISPATCH 模式下，依赖基于公共 IDL 契约，由主控或 Agent 在运行时依据请求报文 DstTag 或调用端点自动路由至具体下游。
                  </span>
                </div>
              )}
              {availableServices.length === 0 && !loadingAvailable && (
                <span className="code-form-help code-color-warning">
                  当前平台暂无其他模块声明的对外服务，请先在供给方 FM 中声明 Service 契约。
                </span>
              )}
            </div>
          ) : (
            <>
              <div className="code-form-item">
                <label className="code-form-label">外部系统标识 / 名称 *:</label>
                <input
                  type="text"
                  className="code-input"
                  value={dependForm.external_system}
                  onChange={(e) => setDependForm({ ...dependForm, external_system: e.target.value })}
                  placeholder="如 AlipayPaymentGateway, LegacyCRM, SMSPlatform"
                />
                <span className="code-form-help">表示未在架构中心纳管但业务依赖的外部第三方子系统</span>
              </div>
              <div className="code-form-item">
                <label className="code-form-label">外部服务名称 (external_service) *:</label>
                <input
                  type="text"
                  className="code-input"
                  value={dependForm.external_service}
                  onChange={(e) => setDependForm({ ...dependForm, external_service: e.target.value })}
                  placeholder="如 alipay.trade.v1.TradeService"
                />
              </div>
            </>
          )}

          <div className="code-form-item">
            <label className="code-form-label">调用说明 / 业务依赖目的:</label>
            <input
              type="text"
              className="code-input"
              value={dependForm.description}
              onChange={(e) => setDependForm({ ...dependForm, description: e.target.value })}
              placeholder="如 订单下单扣库存前调用此服务进行余额校验..."
            />
          </div>
        </div>
      </Drawer>

      {/* ─────────────────────────────────────────────────────────────
          3. N:M 标准架构进程绑定 Drawer
          ───────────────────────────────────────────────────────────── */}
      <Drawer
        open={isProcessDrawerOpen}
        onClose={() => setIsProcessDrawerOpen(false)}
        title={`N:M 物理进程绑定 [${selectedModule?.name || ''}]`}
        subtitle="勾选一个或多个标准架构进程与该功能模块建立 N:M 运行时承载关联"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setIsProcessDrawerOpen(false)}
              disabled={bindingSubmitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleSubmitBindProcess()}
              disabled={bindingSubmitting || selectedArchProcessIdsToBind.length === 0}
              data-testid="submit-nm-binding-btn"
            >
              {bindingSubmitting ? '绑定中...' : `确认绑定 (${selectedArchProcessIdsToBind.length})`}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">选择待关联的标准架构物理进程（可多选）:</label>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '0.45rem', maxHeight: '360px', overflowY: 'auto' }}>
              {effectiveArchProcesses
                .filter(
                  (ap) => !effectiveBindings.some((b) => String(b.arch_process_id) === String(ap.id))
                )
                .map((ap) => {
                  const apIdStr = String(ap.id);
                  const checked = selectedArchProcessIdsToBind.includes(apIdStr);
                  return (
                    <label
                      key={ap.id}
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        padding: '0.5rem 0.7rem',
                        borderRadius: 'var(--radius-sm, 6px)',
                        border: `1px solid ${checked ? 'var(--color-primary)' : 'var(--color-border-primary)'}`,
                        cursor: 'pointer',
                      }}
                    >
                      <span style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => {
                            setSelectedArchProcessIdsToBind((prev) =>
                              prev.includes(apIdStr)
                                ? prev.filter((id) => id !== apIdStr)
                                : [...prev, apIdStr]
                            );
                          }}
                        />
                        <strong>{ap.name}</strong>
                        <span className="code-font-mono code-text-xs code-color-muted">{ap.code}</span>
                      </span>
                      <span className="code-badge code-badge--secondary">
                        {ap.default_listen_port > 0 ? `:${ap.default_listen_port}` : '纯客户端'}
                      </span>
                    </label>
                  );
                })}
              {effectiveArchProcesses.filter(
                (ap) => !effectiveBindings.some((b) => String(b.arch_process_id) === String(ap.id))
              ).length === 0 && (
                <div className="code-empty-pane code-p-sm">
                  暂无可新增绑定的标准物理进程（请先在「物理架构」中创建或纳管）。
                </div>
              )}
            </div>
            <span className="code-form-help">
              模块与标准物理进程支持 N:M 绑定；若两个模块共享同一标准进程，拓扑调用边将识别为进程内/混合调用。
            </span>
          </div>
        </div>
      </Drawer>

      {/* ─────────────────────────────────────────────────────────────
          3.5 登记多实现服务契约 Drawer (CONTRACT_LIB)
          ───────────────────────────────────────────────────────────── */}
      <Drawer
        open={isContractDrawerOpen}
        onClose={() => setIsContractDrawerOpen(false)}
        title={`登记多实现服务契约 [${selectedModule?.name || ''}]`}
        subtitle="在接口契约库中定义多实现 Service 契约，供多个具体功能模块以不同 impl_key 分别实现"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setIsContractDrawerOpen(false)}
              disabled={contractSubmitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="submit-contract-btn"
              onClick={() => void handleSubmitContract()}
              disabled={contractSubmitting || !contractForm.service_name.trim() || isContractClaimConflict}
            >
              {contractSubmitting ? '保存中...' : '确认登记'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <ProtoServiceSelectorField
            intent="CONTRACT"
            mode={contractMode}
            onModeChange={setContractMode}
            serviceName={contractForm.service_name}
            onServiceNameChange={(name) => setContractForm({ ...contractForm, service_name: name })}
            claimableServices={claimableServices}
            loadingClaimable={loadingClaimable}
            allContracts={allContracts}
            testIdPrefix="contract"
          />
          <div className="code-form-item">
            <label className="code-form-label">分支标识说明 (impl_key_label):</label>
            <input
              type="text"
              className="code-input"
              data-testid="contract-impl-key-label-input"
              value={contractForm.impl_key_label}
              onChange={(e) => setContractForm({ ...contractForm, impl_key_label: e.target.value })}
              placeholder="如 渠道标识 (alipay/wechat/unionpay)、账户类型 (personal/enterprise)"
            />
            <span className="code-form-help">说明该契约由各业务模块实现时的分支语义</span>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">契约职责说明:</label>
            <textarea
              className="code-input"
              rows={3}
              value={contractForm.description}
              onChange={(e) => setContractForm({ ...contractForm, description: e.target.value })}
              placeholder="描述该通用服务契约的标准输入输出及业务目标..."
            />
          </div>
        </div>
      </Drawer>

      {/* 4. 依赖拦截指引 Modal */}
      <Modal
        open={!!blockedService}
        onClose={() => setBlockedService(null)}
        title="无法直接删除服务契约"
      >
        <div className="code-blocked-service-modal" style={{ padding: '0.5rem 0' }}>
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: '12px', marginBottom: '1.25rem' }}>
            <div
              style={{
                width: '40px',
                height: '40px',
                borderRadius: '50%',
                backgroundColor: 'rgba(234, 179, 8, 0.12)',
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                flexShrink: 0,
              }}
            >
              <AlertTriangle size={22} style={{ color: 'var(--color-warning)' }} />
            </div>
            <div>
              <h4 style={{ margin: '0 0 6px 0', fontSize: '15px', color: 'var(--color-text-primary)' }}>
                契约正在被其他模块引用消费
              </h4>
              <p style={{ margin: 0, fontSize: '13px', color: 'var(--color-text-secondary)', lineHeight: 1.6 }}>
                对外服务契约 <code className="code-font-mono" style={{ color: 'var(--color-primary)', fontWeight: 600 }}>{blockedService?.service_name}</code> 当前正被以下 <strong style={{ color: 'var(--color-warning)' }}>{blockedService?.downstream_count}</strong> 个功能模块作为服务依赖消费。为保证系统拓扑完整性与调用链稳定，必须先解除依赖。
              </p>
            </div>
          </div>

          <div style={{ marginBottom: '1.25rem' }}>
            <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--color-text-secondary)', marginBottom: '8px' }}>
              消费此服务的功能模块清单：
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '8px', maxHeight: '200px', overflowY: 'auto' }}>
              {blockedService?.downstream_consumers && blockedService.downstream_consumers.length > 0 ? (
                blockedService.downstream_consumers.map((c) => (
                  <div
                    key={c.module_id}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      padding: '8px 12px',
                      borderRadius: 'var(--radius-md)',
                      backgroundColor: 'var(--color-bg-muted)',
                      border: '1px solid var(--color-border-primary)',
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                      <Cpu size={14} style={{ color: 'var(--color-primary)' }} />
                      <span style={{ fontWeight: 600, fontSize: '13px', color: 'var(--color-text-primary)' }}>
                        {c.module_name}
                      </span>
                      <span className="code-tag code-font-mono code-text-xs">
                        {c.module_code}
                      </span>
                      {c.subsystem_name && (
                        <span className="code-text-xs code-color-muted">
                          [{c.subsystem_name}]
                        </span>
                      )}
                    </div>
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--xs"
                      onClick={() => {
                        setBlockedService(null);
                        onSelectModule(String(c.module_id));
                      }}
                      title="点击直接切换并聚焦至该消费模块"
                    >
                      前往解除依赖 →
                    </button>
                  </div>
                ))
              ) : (
                (blockedService?.downstream_modules ?? []).map((modName, idx) => (
                  <div
                    key={idx}
                    style={{
                      padding: '8px 12px',
                      borderRadius: 'var(--radius-md)',
                      backgroundColor: 'var(--color-bg-muted)',
                      border: '1px solid var(--color-border-primary)',
                      fontSize: '13px',
                      color: 'var(--color-text-primary)',
                    }}
                  >
                    {modName}
                  </div>
                ))
              )}
            </div>
          </div>

          <div
            style={{
              padding: '10px 14px',
              backgroundColor: 'var(--color-bg-muted)',
              borderRadius: 'var(--radius-md)',
              fontSize: '12px',
              color: 'var(--color-text-secondary)',
              lineHeight: 1.6,
              marginBottom: '1rem',
            }}
          >
            <strong>💡 解除与删除操作指引：</strong>
            <ol style={{ margin: '4px 0 0 0', paddingLeft: '20px' }}>
              <li>点击上方【前往解除依赖 →】按钮，跳转至对应消费模块；</li>
              <li>在消费模块的【所需依赖服务列表 (DEPEND)】中，点击【解除】移除该依赖；</li>
              <li>返回当前模块，此时该服务契约即可正常点击【删除】。</li>
            </ol>
          </div>

          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setBlockedService(null)}
            >
              我知道了
            </button>
          </div>
        </div>
      </Modal>

      {/* ADR-16 v2.0 存量独占服务归入多实现契约 Modal */}
      <Modal
        open={attachModalOpen}
        onClose={() => setAttachModalOpen(false)}
        title="将存量独占服务归入多实现契约 (ADR-16 v2.0)"
      >
        <div className="code-form" data-testid="attach-exclusive-modal">
          <p className="code-color-muted" style={{ fontSize: '13px', marginBottom: '12px', lineHeight: 1.5 }}>
            将已登记的存量独占服务（如 <code>DH_SyncService</code>）归属到多实现接口契约库 (<code>CONTRACT_LIB</code>) 下管理：
            若服务名与契约名一致则作为共享实现（受 A-09 进程互斥约束），若不一致则保留为自定义发布名实现（复用契约 .pb 解码并豁免 A-09）。
          </p>

          <div className="code-form-item">
            <label className="code-form-label">目标多实现契约 *:</label>
            <select
              className="code-select"
              data-testid="attach-contract-select"
              value={attachTargetContractId}
              onChange={(e) => setAttachTargetContractId(e.target.value)}
            >
              <option value="">-- 请选择目标多实现契约 --</option>
              {allContracts.map((c) => (
                <option key={c.id} value={String(c.id)}>
                  {c.service_name} {c.definer_module ? `(${c.definer_module.name})` : ''}
                </option>
              ))}
            </select>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">待归入的存量独占服务 *:</label>
            <select
              className="code-select"
              data-testid="attach-service-select"
              value={attachForm.service_id}
              onChange={(e) => setAttachForm({ ...attachForm, service_id: e.target.value })}
            >
              <option value="">-- 请选择待归入的存量独占服务 --</option>
              {services
                .filter((s) => !s.contract_id && !attachExclusiveOptions.some((opt) => String(opt.service_id) === String(s.id)))
                .map((s) => (
                  <option key={s.id} value={String(s.id)}>
                    {s.service_name} ({selectedModule?.name || '当前模块'})
                  </option>
                ))}
              {attachExclusiveOptions.map((item) => (
                <option key={item.service_id} value={String(item.service_id)}>
                  {item.service_name} ({item.module_name || '未知模块'})
                </option>
              ))}
            </select>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">实现分支标识 (impl_key) *:</label>
            <input
              type="text"
              className="code-input"
              data-testid="attach-impl-key-input"
              value={attachForm.impl_key}
              onChange={(e) => setAttachForm({ ...attachForm, impl_key: e.target.value })}
              placeholder="如 DH, HK, international 等"
            />
          </div>

          <div className="code-form-item">
            <label style={{ display: 'flex', alignItems: 'center', gap: '8px', cursor: 'pointer', fontSize: '13px' }}>
              <input
                type="checkbox"
                checked={attachForm.convert_dependents_to_dispatch}
                onChange={(e) =>
                  setAttachForm({ ...attachForm, convert_dependents_to_dispatch: e.target.checked })
                }
              />
              <span>仅当服务名与契约名一致时，自动将现有指向该服务的依赖升级为 DISPATCH 泛化契约依赖</span>
            </label>
          </div>

          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '12px' }}>
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setAttachModalOpen(false)}
              disabled={attachSubmitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="attach-submit-btn"
              disabled={
                attachSubmitting ||
                !attachTargetContractId ||
                !attachForm.service_id ||
                !attachForm.impl_key.trim()
              }
              onClick={() => void handleSubmitAttach()}
            >
              {attachSubmitting ? '归入中...' : '确认归入契约'}
            </button>
          </div>
        </div>
      </Modal>
    </div>
  );
};

export default ModuleContractDetailPane;
