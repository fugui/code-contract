import { apiRequest } from './client';
import { AUTH_TOKEN_KEY } from '@code/common';
import { MODULE_BASE_PATH } from '../constants';
import type {
  Subsystem,
  FunctionalGroupTreeNode,
  FunctionalGroup,
  Module,
  ModuleService,
  ModuleDependency,
  AvailableServiceItem,
  ClaimableProtoServiceItem,
  StaticTopologyDTO,
  PaginatedResponse,
  ArchProcessGroup,
  ArchProcess,
  ArchProcessDetailDTO,
  AutoPinnedOverride,
  ServiceContract,
  ModuleKind,
  ArchInboxQuery,
  ArchInboxResponseDTO,
  ClaimServiceItemInput,
  ClaimArchServicesResp,
  SplitMultiImplReq,
  UnclaimArchServiceResp,
  DecideDependencySuggestionReq,
  DecideDependencySuggestionResp,
  AttributionJobDTO,
} from '../types';
import type {
  TopologyGraphDTO,
  SavedNodePosition,
  SavedExpandState,
  SavedFilterState,
  SavedViewport,
  TopologyLayoutDetailDTO,
  TopologyLayoutListResponse,
} from '../types/topology_graph';

export async function listSubsystems(params?: { search?: string; page?: number; page_size?: number }) {
  const query = new URLSearchParams();
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<Subsystem>>(`/arch/subsystems${qs ? `?${qs}` : ''}`);
}

export async function createSubsystem(data: {
  code: string;
  name: string;
  owner_id?: string;
  layer_level?: number;
  description?: string;
}) {
  return apiRequest<Subsystem>('/arch/subsystems', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updateSubsystem(id: string, data: {
  code?: string;
  name: string;
  owner_id?: string;
  layer_level?: number;
  description?: string;
}) {
  return apiRequest<Subsystem>(`/arch/subsystems/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteSubsystem(id: string) {
  return apiRequest<{ message: string }>(`/arch/subsystems/${id}`, {
    method: 'DELETE',
  });
}

export async function getFunctionalGroupTree(subsystemId: string) {
  return apiRequest<{ subsystem_id: string; tree: FunctionalGroupTreeNode[] }>(
    `/arch/functional-groups/tree?subsystem_id=${encodeURIComponent(subsystemId)}`
  );
}

export async function createFunctionalGroup(data: {
  subsystem_id: string;
  parent_id?: string | null;
  code: string;
  name: string;
  sort_order?: number;
  description?: string;
}) {
  return apiRequest<FunctionalGroup>('/arch/functional-groups', {
    method: 'POST',
    body: JSON.stringify({
      ...data,
      subsystem_id: Number(data.subsystem_id),
      parent_id: data.parent_id ? Number(data.parent_id) : null,
    }),
  });
}

export async function updateFunctionalGroup(id: string, data: {
  code?: string;
  name: string;
  sort_order?: number;
  description?: string;
}) {
  return apiRequest<FunctionalGroup>(`/arch/functional-groups/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function moveFunctionalGroup(id: string, data: {
  new_parent_id: string | null;
  sort_order?: number;
}) {
  return apiRequest<{ group: FunctionalGroup; updated_descendants: number }>(`/arch/functional-groups/${id}/move`, {
    method: 'PATCH',
    body: JSON.stringify({
      ...data,
      new_parent_id: data.new_parent_id ? Number(data.new_parent_id) : null,
    }),
  });
}

export async function deleteFunctionalGroup(id: string) {
  return apiRequest<{ message: string }>(`/arch/functional-groups/${id}`, {
    method: 'DELETE',
  });
}

export async function listModules(params?: {
  subsystem_id?: string;
  group_id?: string;
  include_descendants?: boolean;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.subsystem_id) query.set('subsystem_id', params.subsystem_id);
  if (params?.group_id) query.set('group_id', params.group_id);
  if (params?.include_descendants) query.set('include_descendants', 'true');
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<Module>>(`/arch/modules${qs ? `?${qs}` : ''}`);
}

export async function getModule(id: string) {
  return apiRequest<{ module: Module; services: ModuleService[]; dependencies: ModuleDependency[] }>(`/arch/modules/${id}`);
}

export async function createModule(data: {
  group_id: string;
  code: string;
  name: string;
  module_kind?: ModuleKind;
  layer_level?: number;
  owner_id?: string;
  process_id?: string | null;
  description?: string;
}) {
  return apiRequest<Module>('/arch/modules', {
    method: 'POST',
    body: JSON.stringify({
      ...data,
      group_id: Number(data.group_id),
      process_id: data.process_id ? Number(data.process_id) : null,
      owner_id: data.owner_id ? Number(data.owner_id) : undefined,
    }),
  });
}

export async function updateModule(id: string, data: {
  group_id: string;
  code?: string;
  name: string;
  module_kind?: ModuleKind;
  layer_level?: number;
  owner_id?: string;
  process_id?: string | null;
  description?: string;
}) {
  return apiRequest<Module>(`/arch/modules/${id}`, {
    method: 'PUT',
    body: JSON.stringify({
      ...data,
      group_id: Number(data.group_id),
      process_id: data.process_id ? Number(data.process_id) : null,
      owner_id: data.owner_id ? Number(data.owner_id) : undefined,
    }),
  });
}

export async function deleteModule(id: string) {
  return apiRequest<{ message: string }>(`/arch/modules/${id}`, {
    method: 'DELETE',
  });
}

export async function bindModuleProcess(moduleId: string, processId: string | null) {
  return apiRequest<Module>(`/arch/modules/${moduleId}/process-binding`, {
    method: 'POST',
    body: JSON.stringify({ process_id: processId ? Number(processId) : null }),
  });
}

// --- Module Services (PROVIDE) ---
export async function listModuleServices(moduleId: string) {
  return apiRequest<{ items: ModuleService[] }>(`/arch/modules/${moduleId}/services`);
}

export async function createModuleService(moduleId: string, data: {
  service_name: string;
  contract_id?: string | number | null;
  impl_key?: string | null;
  diff_ignore_paths?: string[];
  is_noise_service?: boolean;
  description?: string;
}) {
  return apiRequest<ModuleService>(`/arch/modules/${moduleId}/services`, {
    method: 'POST',
    body: JSON.stringify({
      ...data,
      contract_id: data.contract_id ? Number(data.contract_id) : undefined,
    }),
  });
}

export async function updateModuleService(serviceId: string, data: {
  service_name?: string;
  impl_key?: string;
  diff_ignore_paths: string[];
  is_noise_service?: boolean;
  description?: string;
}) {
  return apiRequest<ModuleService>(`/arch/module-services/${serviceId}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteModuleService(serviceId: string) {
  return apiRequest<{ message: string }>(`/arch/module-services/${serviceId}`, {
    method: 'DELETE',
  });
}

// --- Module Dependencies (DEPEND) ---
export async function listModuleDependencies(moduleId: string) {
  return apiRequest<{ items: ModuleDependency[] }>(`/arch/modules/${moduleId}/dependencies`);
}

export async function createModuleDependency(moduleId: string, data: {
  is_external: boolean;
  external_system?: string;
  external_service?: string;
  service_id?: string;
  contract_id?: string | number;
  description?: string;
}) {
  return apiRequest<ModuleDependency>(`/arch/modules/${moduleId}/dependencies`, {
    method: 'POST',
    body: JSON.stringify({
      ...data,
      service_id: data.service_id ? Number(data.service_id) : undefined,
      contract_id: data.contract_id ? Number(data.contract_id) : undefined,
    }),
  });
}

export async function deleteModuleDependency(depId: string) {
  return apiRequest<{ message: string }>(`/arch/module-dependencies/${depId}`, {
    method: 'DELETE',
  });
}

// --- Service Contracts (CONTRACT_LIB) ---
export async function listServiceContracts(params?: {
  definer_module_id?: string | number;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.definer_module_id) query.set('definer_module_id', String(params.definer_module_id));
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<ServiceContract>>(`/arch/service-contracts${qs ? `?${qs}` : ''}`);
}

export async function getServiceContract(id: string | number) {
  return apiRequest<ServiceContract>(`/arch/service-contracts/${id}`);
}

export async function createServiceContract(data: {
  definer_module_id: string | number;
  service_name: string;
  impl_key_label?: string;
  description?: string;
}) {
  return apiRequest<ServiceContract>('/arch/service-contracts', {
    method: 'POST',
    body: JSON.stringify({
      ...data,
      definer_module_id: Number(data.definer_module_id),
    }),
  });
}

export async function updateServiceContract(id: string | number, data: {
  impl_key_label?: string;
  description?: string;
}) {
  return apiRequest<ServiceContract>(`/arch/service-contracts/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteServiceContract(id: string | number) {
  return apiRequest<{ message: string }>(`/arch/service-contracts/${id}`, {
    method: 'DELETE',
  });
}

export async function convertExclusiveToMultiImplContract(data: {
  service_id: string | number;
  target_definer_module_id: string | number;
  impl_key: string;
  impl_key_label?: string;
  description?: string;
  switch_dependencies_to_dispatch?: boolean;
}) {
  return apiRequest<{ contract: ServiceContract; service?: ModuleService; updated_dependencies_count?: number }>(
    '/arch/service-contracts/convert',
    {
      method: 'POST',
      body: JSON.stringify({
        service_id: Number(data.service_id),
        definer_module_id: Number(data.target_definer_module_id),
        target_definer_module_id: Number(data.target_definer_module_id),
        initial_impl_key: data.impl_key,
        impl_key: data.impl_key,
        impl_key_label: data.impl_key_label,
        description: data.description,
        convert_dependents_to_dispatch: Boolean(data.switch_dependencies_to_dispatch),
        switch_dependencies_to_dispatch: Boolean(data.switch_dependencies_to_dispatch),
      }),
    }
  );
}

export async function attachExclusiveToMultiImplContract(
  contractId: string | number,
  data: {
    service_id: string | number;
    impl_key: string;
    convert_dependents_to_dispatch?: boolean;
  }
) {
  return apiRequest<{
    contract: ServiceContract;
    implementation: ModuleService;
    converted_dependencies: number;
  }>(`/arch/service-contracts/${contractId}/attach`, {
    method: 'POST',
    body: JSON.stringify({
      service_id: Number(data.service_id),
      impl_key: data.impl_key,
      convert_dependents_to_dispatch: Boolean(data.convert_dependents_to_dispatch),
    }),
  });
}

export async function listAvailableServices(excludeModuleId?: string) {
  const query = new URLSearchParams();
  if (excludeModuleId) query.set('exclude_module_id', excludeModuleId);
  const qs = query.toString();
  return apiRequest<{ items: AvailableServiceItem[] }>(`/arch/services/available${qs ? `?${qs}` : ''}`);
}

export async function listClaimableProtoServices() {
  return apiRequest<{ items: ClaimableProtoServiceItem[] }>('/arch/proto-services/claimable');
}

export async function getStaticTopology(params?: { view?: 'LOGICAL' | 'PHYSICAL'; subsystem_id?: string }) {
  const query = new URLSearchParams();
  if (params?.view) query.set('view', params.view);
  if (params?.subsystem_id) query.set('subsystem_id', params.subsystem_id);
  const qs = query.toString();
  return apiRequest<StaticTopologyDTO>(`/arch/topology/static${qs ? `?${qs}` : ''}`);
}

// --- Arch Process Groups (物理进程组) ---
export async function listArchProcessGroups(search?: string) {
  const query = new URLSearchParams();
  if (search) query.set('search', search);
  const qs = query.toString();
  return apiRequest<{ items: ArchProcessGroup[] }>(`/arch/process-groups${qs ? `?${qs}` : ''}`);
}

export async function createArchProcessGroup(data: {
  code: string;
  name: string;
  sort_order?: number;
  description?: string;
}) {
  return apiRequest<ArchProcessGroup>('/arch/process-groups', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updateArchProcessGroup(
  id: string | number,
  data: {
    code?: string;
    name?: string;
    sort_order?: number;
    description?: string;
  }
) {
  return apiRequest<ArchProcessGroup>(`/arch/process-groups/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteArchProcessGroup(id: string | number) {
  return apiRequest<{ message: string }>(`/arch/process-groups/${id}`, {
    method: 'DELETE',
  });
}

// --- Arch Processes (标准架构物理进程) ---
export async function getArchProcessTree(search?: string) {
  const query = new URLSearchParams();
  if (search) query.set('search', search);
  const qs = query.toString();
  return apiRequest<{ items?: ArchProcessGroup[]; tree?: ArchProcessGroup[]; unassigned_module_count?: number }>(
    `/arch/processes/tree${qs ? `?${qs}` : ''}`
  );
}

export async function listArchProcesses(params?: {
  group_id?: string | number;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.group_id) query.set('group_id', String(params.group_id));
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<ArchProcess>>(`/arch/processes${qs ? `?${qs}` : ''}`);
}

export async function getArchProcess(id: string | number) {
  return apiRequest<ArchProcessDetailDTO>(`/arch/processes/${id}`);
}

export async function createArchProcess(data: {
  group_id: string | number;
  code: string;
  name: string;
  default_listen_port: number;
  default_cmd_pattern?: string;
  default_extra_downstreams?: string[];
  module_ids?: (string | number)[];
  sort_order?: number;
  description?: string;
}) {
  return apiRequest<ArchProcess>('/arch/processes', {
    method: 'POST',
    body: JSON.stringify({
      ...data,
      group_id: Number(data.group_id),
      default_listen_port: Number(data.default_listen_port),
    }),
  });
}

export async function updateArchProcess(
  id: string | number,
  data: {
    group_id?: string | number;
    code?: string;
    name?: string;
    default_listen_port?: number;
    default_cmd_pattern?: string;
    default_extra_downstreams?: string[];
    module_ids?: (string | number)[];
    sort_order?: number;
    description?: string;
  }
) {
  return apiRequest<{ arch_process: ArchProcess; auto_pinned_overrides?: AutoPinnedOverride[] }>(
    `/arch/processes/${id}`,
    {
      method: 'PUT',
      body: JSON.stringify({
        ...data,
        group_id: data.group_id ? Number(data.group_id) : undefined,
        default_listen_port: data.default_listen_port !== undefined ? Number(data.default_listen_port) : undefined,
      }),
    }
  );
}

export async function deleteArchProcess(id: string | number) {
  return apiRequest<{ message: string }>(`/arch/processes/${id}`, {
    method: 'DELETE',
  });
}

export async function batchMoveArchProcesses(data: {
  process_ids: (string | number)[];
  target_group_id: string | number;
}) {
  return apiRequest<{
    target_group_id: number;
    target_group_name: string;
    moved_count: number;
    skipped_count: number;
    moved_ids: number[];
  }>('/arch/processes/batch-move', {
    method: 'POST',
    body: JSON.stringify({
      process_ids: data.process_ids.map((id) => Number(id)),
      target_group_id: Number(data.target_group_id),
    }),
  });
}

interface CachedGraph {
  etag: string;
  data: TopologyGraphDTO;
}

const topologyGraphCache = new Map<string, CachedGraph>();

/**
 * 获取全系统分层复合架构拓扑图
 * 内置 (cacheKey -> { etag, data }) 协商缓存并显式处理 304 Not Modified
 */
export async function getTopologyGraph(
  view: 'LOGICAL' | 'PHYSICAL' = 'LOGICAL',
  envAgentId?: string | number | null
): Promise<TopologyGraphDTO> {
  const cacheKey = envAgentId ? `${view}_${envAgentId}` : view;
  const cached = topologyGraphCache.get(cacheKey);
  const token = typeof window !== 'undefined' ? localStorage.getItem(AUTH_TOKEN_KEY) : null;
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
  };
  if (cached?.etag) {
    headers['If-None-Match'] = cached.etag;
  }

  const baseUrl = typeof window !== 'undefined' && Boolean(window.__POWERED_BY_PORTAL__)
    ? `${MODULE_BASE_PATH}/api`
    : '/api';

  const qs = new URLSearchParams();
  qs.set('view', view);
  if (envAgentId) {
    qs.set('env_agent_id', String(envAgentId));
  }

  const res = await fetch(`${baseUrl}/arch/topology/graph?${qs.toString()}`, {
    method: 'GET',
    headers,
  });

  if (res.status === 304 && cached) {
    return cached.data;
  }

  if (!res.ok) {
    const errText = await res.text().catch(() => '');
    throw new Error(`获取架构拓扑图失败 (${res.status}): ${errText}`);
  }

  const data = (await res.json()) as TopologyGraphDTO;
  const etag = res.headers.get('ETag') || data.model_version;
  if (etag) {
    topologyGraphCache.set(cacheKey, { etag, data });
  }

  return data;
}

export function clearTopologyGraphCache(): void {
  topologyGraphCache.clear();
}

// --- Topology Layouts (M19 双层布局持久化与视图书签) ---

export async function listTopologyLayouts(
  view: 'LOGICAL' | 'PHYSICAL' = 'LOGICAL'
): Promise<TopologyLayoutListResponse> {
  return apiRequest<TopologyLayoutListResponse>(
    `/arch/topology/layouts?view=${encodeURIComponent(view)}`
  );
}

export async function getPersonalTopologyLayout(
  id: number | string
): Promise<TopologyLayoutDetailDTO> {
  return apiRequest<TopologyLayoutDetailDTO>(`/arch/topology/layouts/${id}`);
}

export async function upsertCanonicalTopologyLayout(data: {
  view: 'LOGICAL' | 'PHYSICAL';
  name?: string;
  description?: string;
  expected_revision?: number | null;
  structure_version?: string;
  node_positions: Record<string, SavedNodePosition>;
  expand_state: SavedExpandState;
  filter_state: SavedFilterState;
  viewport: SavedViewport;
}): Promise<TopologyLayoutDetailDTO> {
  return apiRequest<TopologyLayoutDetailDTO>('/arch/topology/layouts/canonical', {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function resetCanonicalTopologyLayout(
  view: 'LOGICAL' | 'PHYSICAL'
): Promise<{ message: string; deleted_id: number }> {
  return apiRequest<{ message: string; deleted_id: number }>(
    `/arch/topology/layouts/canonical?view=${encodeURIComponent(view)}`,
    { method: 'DELETE' }
  );
}

export async function createPersonalTopologyLayout(data: {
  view: 'LOGICAL' | 'PHYSICAL';
  name: string;
  description?: string;
  focus_scope?: string;
  is_default?: boolean;
  structure_version?: string;
  node_positions: Record<string, SavedNodePosition>;
  expand_state: SavedExpandState;
  filter_state: SavedFilterState;
  viewport: SavedViewport;
}): Promise<TopologyLayoutDetailDTO> {
  return apiRequest<TopologyLayoutDetailDTO>('/arch/topology/layouts', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updatePersonalTopologyLayout(
  id: number | string,
  data: {
    name?: string;
    description?: string;
    focus_scope?: string;
    is_default?: boolean;
    expected_revision?: number | null;
    structure_version?: string;
    node_positions?: Record<string, SavedNodePosition>;
    expand_state?: SavedExpandState;
    filter_state?: SavedFilterState;
    viewport?: SavedViewport;
  }
): Promise<TopologyLayoutDetailDTO> {
  return apiRequest<TopologyLayoutDetailDTO>(`/arch/topology/layouts/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deletePersonalTopologyLayout(
  id: number | string
): Promise<{ message: string; deleted_id: number }> {
  return apiRequest<{ message: string; deleted_id: number }>(
    `/arch/topology/layouts/${id}`,
    { method: 'DELETE' }
  );
}


// ---------------------------------------------------------------------------
// M32 架构收件箱：未认领/多宿主/放置漂移、依赖建议裁决与归因回补作业
// ---------------------------------------------------------------------------

export async function getArchInbox(params?: ArchInboxQuery) {
  const query = new URLSearchParams();
  if (params?.kind) query.set('kind', params.kind);
  if (params?.arch_process_id) query.set('arch_process_id', String(params.arch_process_id));
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<ArchInboxResponseDTO>(`/arch/inbox${qs ? `?${qs}` : ''}`);
}

export async function claimArchServices(items: ClaimServiceItemInput[]) {
  return apiRequest<ClaimArchServicesResp>('/arch/services/claim', {
    method: 'POST',
    body: JSON.stringify({ items }),
  });
}

export async function splitMultiImpl(body: SplitMultiImplReq) {
  return apiRequest<{
    contract: ServiceContract;
    implementations: ModuleService[];
    attribution_job_id?: number;
  }>('/arch/services/split-multi-impl', {
    method: 'POST',
    body: JSON.stringify(body),
  });
}

export async function claimMultiInstance(body: import('../types').ClaimMultiInstanceReq) {
  return apiRequest<{
    contract: ServiceContract;
    bound_services: ModuleService[];
    converted_dispatch_dep_count: number;
    attribution_job_id?: number;
  }>('/arch/services/claim-multi-instance', {
    method: 'POST',
    body: JSON.stringify(body),
  });
}

export async function unclaimArchService(serviceId: number) {
  return apiRequest<UnclaimArchServiceResp>('/arch/services/unclaim', {
    method: 'POST',
    body: JSON.stringify({ service_id: serviceId }),
  });
}

export async function decideDependencySuggestion(body: DecideDependencySuggestionReq) {
  return apiRequest<DecideDependencySuggestionResp>('/arch/dependency-suggestions/decide', {
    method: 'POST',
    body: JSON.stringify(body),
  });
}

export async function getAttributionJob(id: number) {
  return apiRequest<AttributionJobDTO>(`/attribution-jobs/${id}`);
}

export async function cancelAttributionJob(id: number) {
  return apiRequest<AttributionJobDTO | { message?: string }>(`/attribution-jobs/${id}/cancel`, {
    method: 'POST',
  });
}
