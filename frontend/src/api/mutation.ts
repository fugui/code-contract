import { apiRequest, apiRequestWithErrorPayload } from './client';
import type {
  MutateDebugPayload,
  MutateDebugResponse,
  MutateGoldenSuitePayload,
  MutateGoldenSuiteResponse,
  MutationContextResponse,
  MutationPreviewResponse,
  MutationSeedSourceType,
  OperationSchemaTreeDTO,
  ScopedMockRuleDTO,
  StructuredMockMutation,
  UpdateMutatedItemPayload,
} from '../types';

export async function getRpcRecordMutationContext(
  recordId: number | string
): Promise<MutationContextResponse> {
  return apiRequest<MutationContextResponse>(`/rpc-records/${recordId}/mutation-context`);
}

export async function getSuiteItemMutationContext(
  suiteId: number | string,
  itemId: number | string
): Promise<MutationContextResponse> {
  return apiRequest<MutationContextResponse>(
    `/golden-suites/${suiteId}/items/${itemId}/mutation-context`
  );
}

export async function getOperationSchemaTreeByMethod(
  serviceName: string,
  operation: string
): Promise<OperationSchemaTreeDTO> {
  const q = new URLSearchParams({
    service_name: serviceName,
    operation,
  });
  return apiRequest<OperationSchemaTreeDTO>(
    `/proto-operations/schema-tree/by-method?${q.toString()}`
  );
}

export async function previewMutationWorkbench(payload: {
  source_type: MutationSeedSourceType;
  source_id: number;
  req_payload_json: Record<string, unknown>;
  scoped_mock_overrides?: ScopedMockRuleDTO[];
  scoped_mock_mutations?: StructuredMockMutation[];
}): Promise<MutationPreviewResponse> {
  return apiRequestWithErrorPayload<MutationPreviewResponse>('/mutation-workbench/preview', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function triggerMutateDebugReplay(
  payload: MutateDebugPayload
): Promise<MutateDebugResponse> {
  return apiRequestWithErrorPayload<MutateDebugResponse>('/replay-tasks/mutate-debug', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function saveMutatedGoldenSuiteItem(
  payload: MutateGoldenSuitePayload
): Promise<MutateGoldenSuiteResponse> {
  return apiRequestWithErrorPayload<MutateGoldenSuiteResponse>('/golden-suites/mutate', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateMutatedGoldenSuiteItem(
  suiteId: number,
  itemId: number,
  payload: UpdateMutatedItemPayload
): Promise<MutateGoldenSuiteResponse> {
  return apiRequestWithErrorPayload<MutateGoldenSuiteResponse>(
    `/golden-suites/${suiteId}/items/${itemId}/mutation`,
    {
      method: 'PUT',
      body: JSON.stringify(payload),
    }
  );
}
