import { useCallback, useEffect, useState } from 'react';
import { useClientTable } from '@code/common';
import { useToast } from '../../../utils/toast';
import { getUtf8ByteLength, MAX_RUNTIME_SERVICE_NAME_BYTES } from '../../../utils/serviceName';
import * as archApi from '../../../api/arch';
import type { ProtoServiceInputMode } from '../ProtoServiceSelectorField';
import type {
  ArchProcess,
  AvailableServiceItem,
  BindingRecommendationsResponseDTO,
  ClaimableProtoServiceItem,
  ModuleProcessBindingDTO,
  ModuleService,
  ServiceContract,
} from '../../../types';
import type { ModuleContractDetailPaneProps, ModuleDetailTabKey } from '../ModuleContractDetailPane';

export function useModuleContractDetail(props: ModuleContractDetailPaneProps) {
  const {
    selectedModule,
    services,
    dependencies,
    archProcesses = [],
    bindings: propBindings,
    onCreateService,
    onUpdateServiceIgnorePaths,
    onDeleteService,
    onCreateDependency,
    onBindingChanged,
    onRefreshModuleData,
  } = props;

  const toast = useToast();
  const isContractLib = selectedModule?.module_kind === 'CONTRACT_LIB';

  const [activeTab, setActiveTab] = useState<ModuleDetailTabKey>('services');
  const [inlineEdit, setInlineEdit] = useState<{ serviceId: string | null; input: string }>({
    serviceId: null,
    input: '',
  });
  const [blockedService, setBlockedService] = useState<ModuleService | null>(null);

  // Provide drawer state
  const [provideState, setProvideState] = useState({
    open: false,
    submitting: false,
    mode: 'CLAIM' as ProtoServiceInputMode,
    includeProtoPackage: false,
    form: {
      service_name: '',
      impl_key: '',
      published_service_name: '',
      diff_ignore_paths: '',
      is_noise_service: false,
      description: '',
    },
  });
  const [claimableServices, setClaimableServices] = useState<ClaimableProtoServiceItem[]>([]);
  const [loadingClaimable, setLoadingClaimable] = useState(false);

  // Contracts (CONTRACT_LIB) state
  const [contracts, setContracts] = useState<ServiceContract[]>([]);
  const [loadingContracts, setLoadingContracts] = useState(false);
  const [selectedContractId, setSelectedContractId] = useState<string | number | null>(null);
  const [selectedContractDetail, setSelectedContractDetail] = useState<ServiceContract | null>(null);
  const [allContracts, setAllContracts] = useState<ServiceContract[]>([]);
  const [contractDrawer, setContractDrawer] = useState({
    open: false,
    submitting: false,
    mode: 'CLAIM' as ProtoServiceInputMode,
    form: { service_name: '', impl_key_label: '', description: '' },
  });

  // Attach exclusive service to multi-impl contract modal
  const [attachModal, setAttachModal] = useState({
    open: false,
    submitting: false,
    targetContractId: '',
    exclusiveOptions: [] as AvailableServiceItem[],
    form: { service_id: '', impl_key: '', convert_dependents_to_dispatch: true },
  });

  // Depend drawer state
  const [dependDrawer, setDependDrawer] = useState({
    open: false,
    submitting: false,
    type: 'INTERNAL' as 'INTERNAL' | 'EXTERNAL',
    loadingAvailable: false,
    availableServices: [] as AvailableServiceItem[],
    form: {
      service_id: '',
      contract_id: '',
      depend_mode: 'DISPATCH' as 'DISPATCH' | 'SPECIFIC',
      external_system: '',
      external_service: '',
      description: '',
    },
  });

  // N:M process bindings & recommendations
  const [loadedBindings, setLoadedBindings] = useState<ModuleProcessBindingDTO[]>([]);
  const [loadingBindings, setLoadingBindings] = useState(false);
  const [processDrawer, setProcessDrawer] = useState({
    open: false,
    submitting: false,
    selectedIds: [] as string[],
  });
  const [availableArchProcesses, setAvailableArchProcesses] = useState<ArchProcess[]>(archProcesses);
  const [recommendations, setRecommendations] = useState<BindingRecommendationsResponseDTO | null>(null);
  const [loadingRecs, setLoadingRecs] = useState(false);
  const [selectedRecKeys, setSelectedRecKeys] = useState<Set<string>>(new Set());
  const [recBusy, setRecBusy] = useState(false);

  const effectiveBindings = propBindings !== undefined ? propBindings : loadedBindings;
  const effectiveArchProcesses = archProcesses.length > 0 ? archProcesses : availableArchProcesses;

  const loadContracts = useCallback(async (moduleId: string) => {
    setLoadingContracts(true);
    try {
      const res = await archApi.listServiceContracts({ definer_module_id: moduleId });
      const items = res.items ?? [];
      setContracts(items);
      setSelectedContractId((prev) =>
        prev && items.some((c) => String(c.id) === String(prev)) ? prev : (items[0]?.id ?? null)
      );
    } catch {
      setContracts([]);
    } finally {
      setLoadingContracts(false);
    }
  }, []);

  const loadAllContracts = useCallback(async () => {
    try {
      const res = await archApi.listServiceContracts({ page_size: 200 });
      setAllContracts(res.items ?? []);
    } catch {
      setAllContracts([]);
    }
  }, []);

  const loadContractDetail = useCallback(async (contractId: string | number) => {
    try {
      setSelectedContractDetail(await archApi.getServiceContract(contractId));
    } catch {
      // fallback to list summary
    }
  }, []);

  const loadModuleBindingsAndRecs = useCallback(async (moduleId: string) => {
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
        setRecommendations(await archApi.getBindingRecommendations({ module_element_id: moduleId }));
      } catch {
        setRecommendations(null);
      } finally {
        setLoadingRecs(false);
      }
    }
  }, []);

  useEffect(() => {
    if (selectedModule?.id && isContractLib) void loadContracts(selectedModule.id);
  }, [selectedModule?.id, isContractLib, loadContracts]);

  useEffect(() => {
    void loadAllContracts();
  }, [loadAllContracts]);

  useEffect(() => {
    if (provideState.open || contractDrawer.open) {
      setLoadingClaimable(true);
      void archApi
        .listClaimableProtoServices()
        .then((res) => setClaimableServices(res.items ?? []))
        .catch(() => setClaimableServices([]))
        .finally(() => setLoadingClaimable(false));
      void loadAllContracts();
    }
  }, [provideState.open, contractDrawer.open, loadAllContracts]);

  const selectedContract =
    contracts.find((c) => String(c.id) === String(selectedContractId)) || contracts[0] || null;
  const effectiveContractDetail =
    selectedContractDetail && selectedContract && String(selectedContractDetail.id) === String(selectedContract.id)
      ? selectedContractDetail
      : selectedContract;

  useEffect(() => {
    if (isContractLib && selectedContract?.id) void loadContractDetail(selectedContract.id);
    else setSelectedContractDetail(null);
  }, [isContractLib, selectedContract?.id, loadContractDetail]);

  useEffect(() => {
    if (!selectedModule?.id) return;
    setSelectedRecKeys(new Set());
    void loadModuleBindingsAndRecs(selectedModule.id);
  }, [selectedModule?.id, loadModuleBindingsAndRecs]);

  useEffect(() => {
    if (!processDrawer.open || archProcesses.length > 0 || typeof archApi.listArchProcesses !== 'function') return;
    void archApi
      .listArchProcesses({ page_size: 200 })
      .then((res) => setAvailableArchProcesses(res.items ?? []))
      .catch(() => setAvailableArchProcesses([]));
  }, [processDrawer.open, archProcesses.length]);

  useEffect(() => {
    if (dependDrawer.open && selectedModule) {
      setDependDrawer((d) => ({ ...d, loadingAvailable: true }));
      void archApi
        .listAvailableServices(selectedModule.id)
        .then((res) => setDependDrawer((d) => ({ ...d, availableServices: res.items ?? [], loadingAvailable: false })))
        .catch(() => setDependDrawer((d) => ({ ...d, availableServices: [], loadingAvailable: false })));
    }
  }, [dependDrawer.open, selectedModule]);

  const selectedClaimableItem = claimableServices.find((s) => s.service_name === provideState.form.service_name);
  const selectedContractClaimableItem = claimableServices.find(
    (s) => s.service_name === contractDrawer.form.service_name
  );
  const isContractClaimConflict =
    contractDrawer.mode === 'CLAIM' &&
    Boolean(
      selectedContractClaimableItem?.is_claimed ||
        selectedContractClaimableItem?.is_multi_impl ||
        (contractDrawer.form.service_name &&
          allContracts.some((c) => c.service_name === contractDrawer.form.service_name))
    );
  const matchedContract = allContracts.find((c) => c.service_name === provideState.form.service_name);
  const effectiveProvideServiceName = matchedContract
    ? provideState.form.published_service_name.trim() || matchedContract.service_name
    : provideState.form.service_name.trim();
  const provideServiceNameBytes = getUtf8ByteLength(effectiveProvideServiceName);
  const provideServiceNameTooLong = provideServiceNameBytes > MAX_RUNTIME_SERVICE_NAME_BYTES;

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

  const handleDeleteServiceClick = (svc: ModuleService) => {
    if ((svc.downstream_count || 0) > 0) {
      setBlockedService(svc);
      toast.warning(`服务契约 [${svc.service_name}] 正在被其他模块依赖消费，无法直接删除`);
      return;
    }
    void onDeleteService(svc.id);
  };

  const handleStartEditPaths = (svc: ModuleService) => {
    setInlineEdit({ serviceId: svc.id, input: (svc.diff_ignore_paths ?? []).join(', ') });
  };

  const handleSavePaths = async (svcId: string) => {
    const paths = inlineEdit.input.split(',').map((s) => s.trim()).filter(Boolean);
    await onUpdateServiceIgnorePaths(svcId, paths);
    setInlineEdit({ serviceId: null, input: '' });
  };

  const handleOpenAttachModal = (presetContractId?: string | number, presetServiceId?: string) => {
    setAttachModal({
      open: true,
      submitting: false,
      targetContractId: presetContractId ? String(presetContractId) : allContracts[0]?.id ? String(allContracts[0].id) : '',
      exclusiveOptions: [],
      form: { service_id: presetServiceId || '', impl_key: '', convert_dependents_to_dispatch: true },
    });
    void archApi
      .listAvailableServices()
      .then((res) =>
        setAttachModal((prev) => ({ ...prev, exclusiveOptions: (res.items ?? []).filter((item) => !item.contract_id) }))
      )
      .catch(() => setAttachModal((prev) => ({ ...prev, exclusiveOptions: [] })));
  };

  const handleSubmitAttach = async () => {
    if (!attachModal.targetContractId || !attachModal.form.service_id || !attachModal.form.impl_key.trim()) return;
    setAttachModal((m) => ({ ...m, submitting: true }));
    try {
      const res = await archApi.attachExclusiveToMultiImplContract(attachModal.targetContractId, {
        service_id: attachModal.form.service_id,
        impl_key: attachModal.form.impl_key.trim(),
        convert_dependents_to_dispatch: attachModal.form.convert_dependents_to_dispatch,
      });
      toast.success(
        `已将 [${res.implementation.service_name}] 归入契约 [${res.contract.service_name}]` +
          (res.converted_dependencies > 0 ? `，并同步转换 ${res.converted_dependencies} 条 DISPATCH 依赖` : '')
      );
      setAttachModal((m) => ({ ...m, open: false }));
      if (selectedModule?.id && isContractLib) {
        await loadContracts(selectedModule.id);
        if (selectedContract?.id) await loadContractDetail(selectedContract.id);
      }
      await loadAllContracts();
      await onRefreshModuleData?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '归入多实现契约失败');
    } finally {
      setAttachModal((m) => ({ ...m, submitting: false }));
    }
  };

  const handleSubmitProvide = async () => {
    if (!provideState.form.service_name.trim()) return;
    if (provideServiceNameTooLong) {
      toast.error(`运行期服务名 UTF-8 字节长度为 ${provideServiceNameBytes}B，超过 CROS 63B 上限`);
      return;
    }
    if (matchedContract && !provideState.form.impl_key.trim()) {
      toast.error('实现多实现契约时，分支标识 (impl_key) 为必填项');
      return;
    }
    if (provideState.mode === 'CLAIM' && selectedClaimableItem?.is_claimed && !matchedContract) return;
    setProvideState((s) => ({ ...s, submitting: true }));
    try {
      const paths = provideState.form.diff_ignore_paths.split(',').map((s) => s.trim()).filter(Boolean);
      await onCreateService({
        service_name: matchedContract
          ? provideState.form.published_service_name.trim() || matchedContract.service_name
          : provideState.form.service_name.trim(),
        contract_id: matchedContract ? matchedContract.id : undefined,
        impl_key: matchedContract ? provideState.form.impl_key.trim() : undefined,
        diff_ignore_paths: paths,
        is_noise_service: provideState.form.is_noise_service,
        description: provideState.form.description.trim(),
      });
      setProvideState((s) => ({
        ...s,
        open: false,
        mode: 'CLAIM',
        form: { service_name: '', impl_key: '', published_service_name: '', diff_ignore_paths: '', is_noise_service: false, description: '' },
      }));
    } finally {
      setProvideState((s) => ({ ...s, submitting: false }));
    }
  };

  const handleSubmitContract = async () => {
    if (!selectedModule?.id) return;
    if (!contractDrawer.form.service_name.trim()) {
      toast.error('请输入或选择服务契约名称');
      return;
    }
    if (isContractClaimConflict) return;
    setContractDrawer((s) => ({ ...s, submitting: true }));
    try {
      await archApi.createServiceContract({
        definer_module_id: selectedModule.id,
        service_name: contractDrawer.form.service_name.trim(),
        impl_key_label: contractDrawer.form.impl_key_label.trim(),
        description: contractDrawer.form.description.trim(),
      });
      toast.success(`多实现契约 [${contractDrawer.form.service_name}] 登记成功`);
      setContractDrawer({ open: false, submitting: false, mode: 'CLAIM', form: { service_name: '', impl_key_label: '', description: '' } });
      await loadContracts(selectedModule.id);
      await loadAllContracts();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '登记服务契约失败');
      setContractDrawer((s) => ({ ...s, submitting: false }));
    }
  };

  const handleDeleteContract = async (id: string | number) => {
    try {
      await archApi.deleteServiceContract(id);
      toast.success('服务契约已删除');
      if (selectedModule?.id) await loadContracts(selectedModule.id);
      await loadAllContracts();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除契约失败');
    }
  };

  const handleSubmitDepend = async () => {
    setDependDrawer((s) => ({ ...s, submitting: true }));
    try {
      if (dependDrawer.type === 'INTERNAL') {
        const target = dependDrawer.availableServices.find((s) => String(s.service_id) === String(dependDrawer.form.service_id));
        if (target?.contract_id && dependDrawer.form.depend_mode === 'DISPATCH') {
          await onCreateDependency({ is_external: false, contract_id: target.contract_id, description: dependDrawer.form.description.trim() });
        } else {
          await onCreateDependency({ is_external: false, service_id: dependDrawer.form.service_id, description: dependDrawer.form.description.trim() });
        }
      } else {
        await onCreateDependency({
          is_external: true,
          external_system: dependDrawer.form.external_system.trim(),
          external_service: dependDrawer.form.external_service.trim(),
          description: dependDrawer.form.description.trim(),
        });
      }
      setDependDrawer((s) => ({
        ...s,
        open: false,
        form: { service_id: '', contract_id: '', depend_mode: 'DISPATCH', external_system: '', external_service: '', description: '' },
      }));
    } finally {
      setDependDrawer((s) => ({ ...s, submitting: false }));
    }
  };

  const handleSubmitBindProcess = async () => {
    if (!selectedModule || processDrawer.selectedIds.length === 0) return;
    setProcessDrawer((s) => ({ ...s, submitting: true }));
    try {
      if (processDrawer.selectedIds.length === 1) {
        await archApi.createArchBinding({
          module_element_id: selectedModule.id,
          arch_process_id: processDrawer.selectedIds[0],
          binding_source: 'MANUAL',
          confidence: 'HIGH',
        });
      } else {
        await archApi.batchCreateArchBindings(
          processDrawer.selectedIds.map((apId) => ({
            module_element_id: selectedModule.id,
            arch_process_id: apId,
            binding_source: 'MANUAL',
            confidence: 'HIGH',
          }))
        );
      }
      toast.success(`已新增 ${processDrawer.selectedIds.length} 条物理进程绑定`);
      setProcessDrawer({ open: false, submitting: false, selectedIds: [] });
      await loadModuleBindingsAndRecs(selectedModule.id);
      await onBindingChanged?.();
      await onRefreshModuleData?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '绑定标准物理进程失败');
      setProcessDrawer((s) => ({ ...s, submitting: false }));
    }
  };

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

  return {
    isContractLib,
    activeTab,
    setActiveTab,
    inlineEdit,
    setInlineEdit,
    blockedService,
    setBlockedService,
    provideState,
    setProvideState,
    claimableServices,
    loadingClaimable,
    contracts,
    loadingContracts,
    selectedContract,
    effectiveContractDetail,
    setSelectedContractId,
    allContracts,
    contractDrawer,
    setContractDrawer,
    attachModal,
    setAttachModal,
    dependDrawer,
    setDependDrawer,
    effectiveBindings,
    loadingBindings,
    processDrawer,
    setProcessDrawer,
    effectiveArchProcesses,
    recommendations,
    loadingRecs,
    selectedRecKeys,
    setSelectedRecKeys,
    recBusy,
    selectedClaimableItem,
    isContractClaimConflict,
    matchedContract,
    provideServiceNameBytes,
    provideServiceNameTooLong,
    contractsTable,
    provideTable,
    dependTable,
    handleDeleteServiceClick,
    handleStartEditPaths,
    handleSavePaths,
    handleOpenAttachModal,
    handleSubmitAttach,
    handleSubmitProvide,
    handleSubmitContract,
    handleDeleteContract,
    handleSubmitDepend,
    handleSubmitBindProcess,
    handleDeleteBinding,
    handleConfirmSelectedRecs,
    handleIgnoreSelectedRecs,
  };
}
