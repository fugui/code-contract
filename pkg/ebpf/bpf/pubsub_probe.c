//go:build ignore

#include <linux/bpf.h>
#include <linux/types.h>
#include <linux/ptrace.h>
#include <bpf/bpf_helpers.h>

#ifndef __TARGET_ARCH_x86
#define __TARGET_ARCH_x86
#endif
#include <bpf/bpf_tracing.h>

#define PUBSUB_TOPIC_OFFSET    16
#define PUBSUB_TOPIC_MAX_LEN   64
#define PUBSUB_MAX_PAYLOAD     4096

#define PUBSUB_STAT_CAPTURED   0
#define PUBSUB_STAT_FILTERED   1
#define PUBSUB_STAT_DROPPED    2
#define PUBSUB_STAT_READ_ERR   3

typedef struct {
    __u64 session_id;
    __u64 process_id;
} pubsub_target_proc;

typedef struct {
    __u32 pid;
    char topic[PUBSUB_TOPIC_MAX_LEN];
} pubsub_topic_key;

typedef struct {
    __u64 session_id;
    __u64 process_id;
    __u64 timestamp_ns;
    __u32 pid;
    __u32 tid;
    __u32 uid;
    __u32 orig_len;
    __u32 data_len;
    __u8  truncated;
    __u8  pad[3];
    char  topic[PUBSUB_TOPIC_MAX_LEN];
    __u8  data[PUBSUB_MAX_PAYLOAD];
} pubsub_uprobe_event;

const pubsub_target_proc *__unused_ptp __attribute__((unused));
const pubsub_topic_key *__unused_ptk __attribute__((unused));
const pubsub_uprobe_event *__unused_pue __attribute__((unused));

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, __u32);
    __type(value, pubsub_target_proc);
} pubsub_target_pids_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 256);
    __type(key, pubsub_topic_key);
    __type(value, __u8);
} pubsub_topic_whitelist_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 4 * 1024 * 1024); // 4MB
} pubsub_ringbuf SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
    __uint(max_entries, 4);
    __type(key, __u32);
    __type(value, __u64);
} pubsub_stats_map SEC(".maps");

static __always_inline void pubsub_incr_stat(__u32 idx) {
    __u64 *val = bpf_map_lookup_elem(&pubsub_stats_map, &idx);
    if (val) {
        (*val)++;
    }
}

// PUBSUB_ProduceDataOneWay(hTopicHandle, pcMsgBuf, uiBufLength, pstAttr)
// rdi (hTopicHandle) -> DOPHI_PUB_TOPIC_S, +16 offset = acPubTopicName[64]
// rsi (pcMsgBuf)     -> serialized SWP DataWithTrace bytes
// rdx (uiBufLength)  -> payload byte length
SEC("uprobe/PUBSUB_ProduceDataOneWay")
int pubsub_produce_oneway(struct pt_regs *ctx) {
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(pid_tgid >> 32);
    __u32 tid = (__u32)pid_tgid;

    pubsub_target_proc *tp = bpf_map_lookup_elem(&pubsub_target_pids_map, &pid);
    if (!tp || tp->session_id == 0) {
        return 0;
    }

    __u64 h_topic_handle = (__u64)PT_REGS_PARM1(ctx);
    __u64 pc_msg_buf = (__u64)PT_REGS_PARM2(ctx);
    __u32 ui_buf_len = (__u32)PT_REGS_PARM3(ctx);

    if (h_topic_handle == 0 || pc_msg_buf == 0 || ui_buf_len == 0) {
        return 0;
    }

    pubsub_topic_key tkey;
    __builtin_memset(&tkey, 0, sizeof(tkey));
    tkey.pid = pid;
    long n = bpf_probe_read_user_str(tkey.topic, sizeof(tkey.topic), (const void *)(h_topic_handle + PUBSUB_TOPIC_OFFSET));
    // 长度包含 NUL。区分合法的 63B topic 和被截断的同前缀输入。
    char last = 0;
    if (n <= 1 || (n == PUBSUB_TOPIC_MAX_LEN &&
        (bpf_probe_read_user(&last, 1, (const void *)(h_topic_handle + PUBSUB_TOPIC_OFFSET + PUBSUB_TOPIC_MAX_LEN - 1)) || last))) {
        pubsub_incr_stat(PUBSUB_STAT_READ_ERR);
        return 0;
    }

    __u8 *allowed = bpf_map_lookup_elem(&pubsub_topic_whitelist_map, &tkey);
    if (!allowed || *allowed == 0) {
        pubsub_incr_stat(PUBSUB_STAT_FILTERED);
        return 0;
    }

    pubsub_uprobe_event *evt = bpf_ringbuf_reserve(&pubsub_ringbuf, sizeof(*evt), 0);
    if (!evt) {
        pubsub_incr_stat(PUBSUB_STAT_DROPPED);
        return 0;
    }

    __u32 copy_len = ui_buf_len;
    __u8 truncated = 0;
    if (copy_len > PUBSUB_MAX_PAYLOAD) {
        copy_len = PUBSUB_MAX_PAYLOAD;
        truncated = 1;
    }

    evt->session_id = tp->session_id;
    evt->process_id = tp->process_id;
    evt->timestamp_ns = bpf_ktime_get_ns();
    evt->pid = pid;
    evt->tid = tid;
    evt->uid = (__u32)(bpf_get_current_uid_gid() & 0xFFFFFFFFULL);
    evt->orig_len = ui_buf_len;
    evt->data_len = copy_len;
    evt->truncated = truncated;
    evt->pad[0] = 0;
    evt->pad[1] = 0;
    evt->pad[2] = 0;
    __builtin_memcpy(evt->topic, tkey.topic, PUBSUB_TOPIC_MAX_LEN);

    if (copy_len == PUBSUB_MAX_PAYLOAD) {
        if (bpf_probe_read_user(evt->data, PUBSUB_MAX_PAYLOAD, (const void *)pc_msg_buf) != 0) {
            bpf_ringbuf_discard(evt, 0);
            pubsub_incr_stat(PUBSUB_STAT_READ_ERR);
            return 0;
        }
    } else {
        __u32 bounded_len = copy_len & (PUBSUB_MAX_PAYLOAD - 1);
        if (bounded_len > 0) {
            if (bpf_probe_read_user(evt->data, bounded_len, (const void *)pc_msg_buf) != 0) {
                bpf_ringbuf_discard(evt, 0);
                pubsub_incr_stat(PUBSUB_STAT_READ_ERR);
                return 0;
            }
        }
    }

    bpf_ringbuf_submit(evt, 0);
    pubsub_incr_stat(PUBSUB_STAT_CAPTURED);
    return 0;
}

char LICENSE[] SEC("license") = "GPL";
