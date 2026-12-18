import { apiRequest } from './client';
import type {
  PubSubTopologyEdgesResponseDTO,
  SchemaImportsResponseDTO,
} from '../types/topology_graph';

export function getTopologySchemaImports(params?: {
  subsystem_id?: number;
  include_base_lib?: boolean;
}): Promise<SchemaImportsResponseDTO> {
  const qs = new URLSearchParams();
  if (params?.subsystem_id && params.subsystem_id > 0) {
    qs.set('subsystem_id', String(params.subsystem_id));
  }
  if (params?.include_base_lib) {
    qs.set('include_base_lib', 'true');
  }
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<SchemaImportsResponseDTO>(`/topology/schema-imports${suffix}`);
}

export function getTopologyPubSubEvents(): Promise<PubSubTopologyEdgesResponseDTO> {
  return apiRequest<PubSubTopologyEdgesResponseDTO>('/topology/pubsub-events');
}
