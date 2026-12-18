import { afterEach, describe, expect, it, vi } from 'vitest';
import * as client from '../client';
import { changeRecording } from '../recording';

const impact = { owner_name: '录制人', duration_seconds: 23, processes: [{ id: 6 }] };
const preview = new client.ApiRequestError('预览', 409, { code: 'SHARED_RECORDING_CONFIRM_REQUIRED', impact });
afterEach(() => vi.restoreAllMocks());

describe('共享录制仅在服务器要求时确认一次', () => {
  it('自己的录制直接停止', async () => {
    const send = vi.spyOn(client, 'apiRequestWithErrorPayload').mockResolvedValue({});
    const review = vi.fn();
    await changeRecording('2', undefined, review);
    expect(review).not.toHaveBeenCalled();
    expect(send.mock.calls.map(([url]) => url)).toEqual(['/recording-sessions/2/stop']);
  });
  it('取消预览不会提交', async () => {
    const send = vi.spyOn(client, 'apiRequestWithErrorPayload').mockRejectedValue(preview);
    const review = vi.fn().mockResolvedValue(false);
    await expect(changeRecording('2', undefined, review)).resolves.toBeUndefined();
    expect(review).toHaveBeenCalledWith(impact);
    expect(send).toHaveBeenCalledTimes(1);
  });
  it('只确认并移除选中的进程，不循环重试', async () => {
    const send = vi.spyOn(client, 'apiRequestWithErrorPayload').mockRejectedValue(preview);
    const review = vi.fn().mockResolvedValue(true);
    await expect(changeRecording('2', '6', review)).rejects.toBe(preview);
    expect(review).toHaveBeenCalledTimes(1);
    expect(send.mock.calls.map(([url]) => url)).toEqual([
      '/recording-sessions/2/processes/6', '/recording-sessions/2/processes/6?confirm_shared=true',
    ]);
    expect(send.mock.calls[1][1]?.method).toBe('DELETE');
  });
  it.each([403, 409])('私有越权或普通冲突 %s 不重试', async status => {
    const error = new client.ApiRequestError('失败', status, {});
    const send = vi.spyOn(client, 'apiRequestWithErrorPayload').mockRejectedValue(error);
    const review = vi.fn();
    await expect(changeRecording('2', undefined, review)).rejects.toBe(error);
    expect(review).not.toHaveBeenCalled();
    expect(send).toHaveBeenCalledTimes(1);
  });
});
