//go:build ignore

#include <linux/bpf.h>
#include <linux/types.h>
#include <linux/ptrace.h>
#include <bpf/bpf_helpers.h>

#ifndef __TARGET_ARCH_x86
#define __TARGET_ARCH_x86
#endif
#include <bpf/bpf_tracing.h>

// ABI offsets (ADR-46 Appendix A.1, live-verified on libdophipubsub.so):
// DOPHI_PUB_TOPIC_S: +16 acPubTopicName[64], +88 ullTopicID
// DOPHI_SUB_TOPIC_S: +16 acSubTopicName[64], +80 ucTopicNameLen, +96 ullTopicID
// PUBSUB_CONSUME_MSG_S: +0 ppucMsg (uint8**), +8 uiMsgLen (uint32), +12 usExternHeadLen (uint16)
#define PUBSUB_TOPIC_OFFSET           16
#define PUBSUB_PUB_TOPIC_ID_OFFSET    88
#define PUBSUB_SUB_TOPIC_LEN_OFFSET   80
#define PUBSUB_SUB_TOPIC_ID_OFFSET    96
#define PUBSUB_CONSUME_PPUC_OFFSET    0
#define PUBSUB_CONSUME_MSGLEN_OFFSET  8
#define PUBSUB_CONSUME_EXTLEN_OFFSET  12
#define PUBSUB_MAX_EXT_HEAD_LEN       256

#define PUBSUB_TOPIC_MAX_LEN          64
#define PUBSUB_MAX_PAYLOAD            4096 // MUST remain power of 2 (ADR-46 D1.5)

// Side & channel constants
#define PUBSUB_SIDE_PUB               0
#define PUBSUB_SIDE_DELIVER           1

#define PUBSUB_CHAN_CONTRACT          0
#define PUBSUB_CHAN_OBSERVATION       1

// PID-level authorization mode bitmask (decoupled from sampling policy, ADR-46 D1)
#define PUBSUB_MODE_CONTRACT_PUB      (1U << 0)
#define PUBSUB_MODE_BLIND_PUB         (1U << 1)
#define PUBSUB_MODE_BLIND_SUB         (1U << 2)

// Per-(pid, side, topic) policy values (ADR-46 D2.1)
#define PUBSUB_POLICY_NONE               0
#define PUBSUB_POLICY_CONTRACT_EXEMPT    1
#define PUBSUB_POLICY_USER_PROMOTED      2
#define PUBSUB_POLICY_DEFAULT_DOWNSAMPLE 3

// P-2 runtime ABI error codes (ADR-46 D1.2)
#define PUBSUB_ABI_OK                 0
#define PUBSUB_ABI_ERR_NULL_ARG       1
#define PUBSUB_ABI_ERR_TOPIC_LEN      2
#define PUBSUB_ABI_ERR_TOPIC_READ     3
#define PUBSUB_ABI_ERR_PPUC_NULL      4
#define PUBSUB_ABI_ERR_MSG_PTR_NULL   5
#define PUBSUB_ABI_ERR_EXT_HEAD       6

// Per-CPU stats indices
#define PUBSUB_STAT_CAPTURED          0
#define PUBSUB_STAT_FILTERED          1
#define PUBSUB_STAT_DROPPED           2
#define PUBSUB_STAT_READ_ERR          3
#define PUBSUB_STAT_OBS_PRE_HITS      4
#define PUBSUB_STAT_OBS_SUPPRESSED    5
#define PUBSUB_STAT_OBS_DROPPED       6
#define PUBSUB_STAT_OBS_CAPTURED      7
#define PUBSUB_STAT_P2_ABI_ERR        8
#define PUBSUB_STAT_MAX               12

// Default sliding window rate-limiting parameters (ADR-46 D2.2): 100 hits / 5s / proc -> 1/10
#define PUBSUB_DEFAULT_WINDOW_NS      5000000000ULL
#define PUBSUB_DEFAULT_THRESHOLD      100U
#define PUBSUB_DEFAULT_SAMPLE_N       10U

typedef struct {
    __u64 session_id;
    __u64 process_id;
    __u32 mode_flags;
    __u32 reserved;
} pubsub_target_proc;

typedef struct {
    __u32 pid;
    __u8  side;
    __u8  pad[3];
    char  topic[PUBSUB_TOPIC_MAX_LEN];
} pubsub_topic_key;

typedef struct {
    __u64 window_ns;
    __u32 threshold;
    __u32 sample_every_n;
} pubsub_rate_config;

typedef struct {
    __u64 window_start_ns;
    __u32 window_count;
    __u32 suppressed_since_last;
    __u64 total_hits;
    __u64 total_suppressed;
} pubsub_rate_state;

// Wire layout preserves offsets 0..112 and data[4096] at offset 112 for backward compatibility,
// with 8-byte aligned ADR-46 trailer immediately following data[4096] at offset 4208.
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
    __u8  side;
    __u8  channel;
    __u8  abi_err;
    char  topic[PUBSUB_TOPIC_MAX_LEN];
    __u8  data[PUBSUB_MAX_PAYLOAD];
    __u64 topic_id;
    __u32 sample_rate;
    __u32 ext_head_len;
    __u64 suppressed_count;
} pubsub_uprobe_event;

const pubsub_target_proc *__unused_ptp __attribute__((unused));
const pubsub_topic_key *__unused_ptk __attribute__((unused));
const pubsub_rate_config *__unused_prc __attribute__((unused));
const pubsub_rate_state *__unused_prs __attribute__((unused));
const pubsub_uprobe_event *__unused_pue __attribute__((unused));

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, __u32);
    __type(value, pubsub_target_proc);
} pubsub_target_pids_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, pubsub_topic_key);
    __type(value, __u8);
} pubsub_topic_whitelist_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_ARRAY);
    __uint(max_entries, 1);
    __type(key, __u32);
    __type(value, pubsub_rate_config);
} pubsub_config_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_LRU_HASH);
    __uint(max_entries, 2048);
    __type(key, pubsub_topic_key);
    __type(value, pubsub_rate_state);
} pubsub_rate_map SEC(".maps");

// Dedicated contract event ringbuf (0x09) - hard isolated from observation floods (ADR-46 D2.3)
struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 4 * 1024 * 1024); // 4MB
} pubsub_ringbuf SEC(".maps");

// Dedicated blind observation ringbuf (0x0A)
struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 4 * 1024 * 1024); // 4MB
} pubsub_obs_ringbuf SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
    __uint(max_entries, PUBSUB_STAT_MAX);
    __type(key, __u32);
    __type(value, __u64);
} pubsub_stats_map SEC(".maps");

static __always_inline void pubsub_incr_stat(__u32 idx) {
    __u64 *val = bpf_map_lookup_elem(&pubsub_stats_map, &idx);
    if (val) {
        (*val)++;
    }
}

static __always_inline void pubsub_load_rate_cfg(pubsub_rate_config *out) {
    __u32 z = 0;
    pubsub_rate_config *cfg = bpf_map_lookup_elem(&pubsub_config_map, &z);
    if (cfg && cfg->window_ns > 0 && cfg->threshold > 0 && cfg->sample_every_n > 0) {
        out->window_ns = cfg->window_ns;
        out->threshold = cfg->threshold;
        out->sample_every_n = cfg->sample_every_n;
        return;
    }
    out->window_ns = PUBSUB_DEFAULT_WINDOW_NS;
    out->threshold = PUBSUB_DEFAULT_THRESHOLD;
    out->sample_every_n = PUBSUB_DEFAULT_SAMPLE_N;
}

// Evaluates observation downsampling. Returns 1 if sample should be kept, 0 if suppressed.
static __always_inline int pubsub_eval_obs_sample(
    pubsub_topic_key *tkey,
    __u8 policy,
    __u64 now_ns,
    __u32 *out_sample_rate,
    __u64 *out_suppressed
) {
    pubsub_incr_stat(PUBSUB_STAT_OBS_PRE_HITS);
    *out_sample_rate = 1;
    *out_suppressed = 0;

    pubsub_rate_state *st = bpf_map_lookup_elem(&pubsub_rate_map, tkey);
    if (!st) {
        pubsub_rate_state init_st;
        __builtin_memset(&init_st, 0, sizeof(init_st));
        init_st.window_start_ns = now_ns;
        init_st.window_count = 1;
        init_st.total_hits = 1;
        bpf_map_update_elem(&pubsub_rate_map, tkey, &init_st, BPF_ANY);
        return 1;
    }

    pubsub_rate_config cfg;
    pubsub_load_rate_cfg(&cfg);

    st->total_hits++;
    if (now_ns < st->window_start_ns || (now_ns - st->window_start_ns) >= cfg.window_ns) {
        st->window_start_ns = now_ns;
        st->window_count = 1;
    } else {
        st->window_count++;
    }

    // CONTRACT_EXEMPT or USER_PROMOTED bypasses downsampling completely
    if (policy == PUBSUB_POLICY_CONTRACT_EXEMPT || policy == PUBSUB_POLICY_USER_PROMOTED) {
        *out_sample_rate = 1;
        *out_suppressed = st->suppressed_since_last;
        st->suppressed_since_last = 0;
        return 1;
    }

    int should_downsample = 0;
    if (policy == PUBSUB_POLICY_DEFAULT_DOWNSAMPLE) {
        should_downsample = 1;
    } else if (st->window_count > cfg.threshold) {
        should_downsample = 1;
    }

    if (!should_downsample || cfg.sample_every_n <= 1) {
        *out_sample_rate = 1;
        *out_suppressed = st->suppressed_since_last;
        st->suppressed_since_last = 0;
        return 1;
    }

    // Keep 1 out of every sample_every_n hits
    if ((st->window_count % cfg.sample_every_n) != 1) {
        st->suppressed_since_last++;
        st->total_suppressed++;
        pubsub_incr_stat(PUBSUB_STAT_OBS_SUPPRESSED);
        return 0;
    }

    *out_sample_rate = cfg.sample_every_n;
    *out_suppressed = st->suppressed_since_last;
    st->suppressed_since_last = 0;
    return 1;
}

static __always_inline int pubsub_emit_event(
    void *rb_map,
    pubsub_target_proc *tp,
    __u32 pid,
    __u32 tid,
    __u64 now_ns,
    __u8 side,
    __u8 channel,
    __u8 abi_err,
    const char *topic,
    __u64 topic_id,
    __u64 payload_ptr,
    __u32 net_len,
    __u32 ext_head_len,
    __u32 sample_rate,
    __u64 suppressed_count
) {
    pubsub_uprobe_event *evt = bpf_ringbuf_reserve(rb_map, sizeof(*evt), 0);
    if (!evt) {
        if (channel == PUBSUB_CHAN_CONTRACT) {
            pubsub_incr_stat(PUBSUB_STAT_DROPPED);
        } else {
            pubsub_incr_stat(PUBSUB_STAT_OBS_DROPPED);
        }
        return 0;
    }

    __u32 copy_len = net_len;
    __u8 truncated = 0;
    if (copy_len > PUBSUB_MAX_PAYLOAD) {
        copy_len = PUBSUB_MAX_PAYLOAD;
        truncated = 1;
    }

    evt->session_id = tp->session_id;
    evt->process_id = tp->process_id;
    evt->timestamp_ns = now_ns;
    evt->pid = pid;
    evt->tid = tid;
    evt->uid = (__u32)(bpf_get_current_uid_gid() & 0xFFFFFFFFULL);
    evt->orig_len = net_len;
    evt->data_len = copy_len;
    evt->truncated = truncated;
    evt->side = side;
    evt->channel = channel;
    evt->abi_err = abi_err;
    if (topic) {
        __builtin_memcpy(evt->topic, topic, PUBSUB_TOPIC_MAX_LEN);
    } else {
        __builtin_memset(evt->topic, 0, PUBSUB_TOPIC_MAX_LEN);
    }
    evt->topic_id = topic_id;
    evt->sample_rate = sample_rate;
    evt->ext_head_len = ext_head_len;
    evt->suppressed_count = suppressed_count;

    if (abi_err == PUBSUB_ABI_OK && payload_ptr != 0 && copy_len > 0) {
        if (copy_len == PUBSUB_MAX_PAYLOAD) {
            if (bpf_probe_read_user(evt->data, PUBSUB_MAX_PAYLOAD, (const void *)payload_ptr) != 0) {
                bpf_ringbuf_discard(evt, 0);
                pubsub_incr_stat(PUBSUB_STAT_READ_ERR);
                return 0;
            }
        } else {
            __u32 bounded_len = copy_len & (PUBSUB_MAX_PAYLOAD - 1);
            if (bounded_len > 0) {
                if (bpf_probe_read_user(evt->data, bounded_len, (const void *)payload_ptr) != 0) {
                    bpf_ringbuf_discard(evt, 0);
                    pubsub_incr_stat(PUBSUB_STAT_READ_ERR);
                    return 0;
                }
            }
        }
    }

    bpf_ringbuf_submit(evt, 0);
    if (channel == PUBSUB_CHAN_CONTRACT) {
        pubsub_incr_stat(PUBSUB_STAT_CAPTURED);
    } else {
        pubsub_incr_stat(PUBSUB_STAT_OBS_CAPTURED);
    }
    return 0;
}

static __always_inline void pubsub_emit_p2_abi_err(
    pubsub_target_proc *tp,
    __u32 pid,
    __u32 tid,
    __u64 now_ns,
    __u8 abi_err
) {
    pubsub_incr_stat(PUBSUB_STAT_P2_ABI_ERR);
    pubsub_emit_event(
        &pubsub_obs_ringbuf, tp, pid, tid, now_ns,
        PUBSUB_SIDE_DELIVER, PUBSUB_CHAN_OBSERVATION, abi_err,
        0, 0, 0, 0, 0, 1, 0
    );
}

// P-1: PUBSUB_ProduceDataOneWay(hTopicHandle, pcMsgBuf, uiBufLength, pstAttr)
// rdi (hTopicHandle) -> DOPHI_PUB_TOPIC_S: +16 acPubTopicName[64], +88 ullTopicID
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
    __u32 mode = tp->mode_flags;
    if ((mode & (PUBSUB_MODE_CONTRACT_PUB | PUBSUB_MODE_BLIND_PUB)) == 0) {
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
    tkey.side = PUBSUB_SIDE_PUB;
    long n = bpf_probe_read_user_str(tkey.topic, sizeof(tkey.topic), (const void *)(h_topic_handle + PUBSUB_TOPIC_OFFSET));
    // 长度包含 NUL。区分合法的 63B topic 和被截断的同前缀输入。
    char last = 0;
    if (n <= 1 || (n == PUBSUB_TOPIC_MAX_LEN &&
        (bpf_probe_read_user(&last, 1, (const void *)(h_topic_handle + PUBSUB_TOPIC_OFFSET + PUBSUB_TOPIC_MAX_LEN - 1)) || last))) {
        pubsub_incr_stat(PUBSUB_STAT_READ_ERR);
        return 0;
    }

    __u8 policy = PUBSUB_POLICY_NONE;
    __u8 *policy_ptr = bpf_map_lookup_elem(&pubsub_topic_whitelist_map, &tkey);
    if (policy_ptr) {
        policy = *policy_ptr;
    }

    // Classification BEFORE payload copy & ringbuf reserve (ADR-46 D1 & D2.3)
    __u64 now_ns = bpf_ktime_get_ns();
    __u64 topic_id = 0;
    bpf_probe_read_user(&topic_id, sizeof(topic_id), (const void *)(h_topic_handle + PUBSUB_PUB_TOPIC_ID_OFFSET));

    if (policy == PUBSUB_POLICY_CONTRACT_EXEMPT && (mode & PUBSUB_MODE_CONTRACT_PUB)) {
        return pubsub_emit_event(
            &pubsub_ringbuf, tp, pid, tid, now_ns,
            PUBSUB_SIDE_PUB, PUBSUB_CHAN_CONTRACT, PUBSUB_ABI_OK,
            tkey.topic, topic_id, pc_msg_buf, ui_buf_len, 0, 1, 0
        );
    }

    if ((mode & PUBSUB_MODE_BLIND_PUB) == 0) {
        // auto_publisher_heal or blind-off: strictly drop unauthorized topic BEFORE copy & reserve
        pubsub_incr_stat(PUBSUB_STAT_FILTERED);
        return 0;
    }

    __u32 sample_rate = 1;
    __u64 suppressed = 0;
    if (!pubsub_eval_obs_sample(&tkey, policy, now_ns, &sample_rate, &suppressed)) {
        return 0;
    }

    return pubsub_emit_event(
        &pubsub_obs_ringbuf, tp, pid, tid, now_ns,
        PUBSUB_SIDE_PUB, PUBSUB_CHAN_OBSERVATION, PUBSUB_ABI_OK,
        tkey.topic, topic_id, pc_msg_buf, ui_buf_len, 0, sample_rate, suppressed
    );
}

// P-2: pubsubSubscribePassiveProc(pstSubTopic, pstConsumeMsg, ...)
// rdi (pstSubTopic)   -> DOPHI_SUB_TOPIC_S: +16 acSubTopicName[64], +80 ucTopicNameLen, +96 ullTopicID
// rsi (pstConsumeMsg) -> PUBSUB_CONSUME_MSG_S: +0 ppucMsg (uint8**), +8 uiMsgLen, +12 usExternHeadLen
SEC("uprobe/pubsubSubscribePassiveProc")
int pubsub_subscribe_passive(struct pt_regs *ctx) {
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(pid_tgid >> 32);
    __u32 tid = (__u32)pid_tgid;

    pubsub_target_proc *tp = bpf_map_lookup_elem(&pubsub_target_pids_map, &pid);
    if (!tp || tp->session_id == 0) {
        return 0;
    }
    if ((tp->mode_flags & PUBSUB_MODE_BLIND_SUB) == 0) {
        return 0;
    }

    __u64 now_ns = bpf_ktime_get_ns();
    __u64 sub_topic_ptr = (__u64)PT_REGS_PARM1(ctx);
    __u64 consume_msg_ptr = (__u64)PT_REGS_PARM2(ctx);
    if (sub_topic_ptr == 0 || consume_msg_ptr == 0) {
        pubsub_emit_p2_abi_err(tp, pid, tid, now_ns, PUBSUB_ABI_ERR_NULL_ARG);
        return 0;
    }

    // Runtime ABI check #1: ucTopicNameLen (+80) must match acSubTopicName (+16) and satisfy 0 < len < 64
    __u8 uc_topic_len = 0;
    if (bpf_probe_read_user(&uc_topic_len, sizeof(uc_topic_len), (const void *)(sub_topic_ptr + PUBSUB_SUB_TOPIC_LEN_OFFSET)) != 0 ||
        uc_topic_len == 0 || uc_topic_len >= PUBSUB_TOPIC_MAX_LEN) {
        pubsub_emit_p2_abi_err(tp, pid, tid, now_ns, PUBSUB_ABI_ERR_TOPIC_LEN);
        return 0;
    }

    pubsub_topic_key tkey;
    __builtin_memset(&tkey, 0, sizeof(tkey));
    tkey.pid = pid;
    tkey.side = PUBSUB_SIDE_DELIVER;
    long n = bpf_probe_read_user_str(tkey.topic, sizeof(tkey.topic), (const void *)(sub_topic_ptr + PUBSUB_TOPIC_OFFSET));
    if (n <= 1 || (__u32)(n - 1) != (__u32)uc_topic_len) {
        pubsub_emit_p2_abi_err(tp, pid, tid, now_ns, PUBSUB_ABI_ERR_TOPIC_READ);
        return 0;
    }

    // Runtime ABI check #2: ppucMsg (+0) double dereference with staged null checks
    __u64 ppuc_msg = 0;
    if (bpf_probe_read_user(&ppuc_msg, sizeof(ppuc_msg), (const void *)(consume_msg_ptr + PUBSUB_CONSUME_PPUC_OFFSET)) != 0 || ppuc_msg == 0) {
        pubsub_emit_p2_abi_err(tp, pid, tid, now_ns, PUBSUB_ABI_ERR_PPUC_NULL);
        return 0;
    }
    __u64 msg_ptr = 0;
    if (bpf_probe_read_user(&msg_ptr, sizeof(msg_ptr), (const void *)ppuc_msg) != 0 || msg_ptr == 0) {
        pubsub_emit_p2_abi_err(tp, pid, tid, now_ns, PUBSUB_ABI_ERR_MSG_PTR_NULL);
        return 0;
    }

    // Runtime ABI check #3: usExternHeadLen <= uiMsgLen && usExternHeadLen <= 256 (compatible with 0 and 20)
    __u32 ui_msg_len = 0;
    __u16 us_ext_head_len = 0;
    if (bpf_probe_read_user(&ui_msg_len, sizeof(ui_msg_len), (const void *)(consume_msg_ptr + PUBSUB_CONSUME_MSGLEN_OFFSET)) != 0 ||
        bpf_probe_read_user(&us_ext_head_len, sizeof(us_ext_head_len), (const void *)(consume_msg_ptr + PUBSUB_CONSUME_EXTLEN_OFFSET)) != 0 ||
        (__u32)us_ext_head_len > ui_msg_len || us_ext_head_len > PUBSUB_MAX_EXT_HEAD_LEN) {
        pubsub_emit_p2_abi_err(tp, pid, tid, now_ns, PUBSUB_ABI_ERR_EXT_HEAD);
        return 0;
    }

    // Kernel-side extern head stripping BEFORE truncation check (ADR-46 D1.5):
    // 4096B net DataWithTrace + 20B extern head = 4116B => net_len = 4096 => truncated = 0, full 4096B kept!
    __u32 net_len = ui_msg_len - (__u32)us_ext_head_len;
    __u64 dwt_ptr = msg_ptr + (__u64)us_ext_head_len;

    __u8 policy = PUBSUB_POLICY_NONE;
    __u8 *policy_ptr = bpf_map_lookup_elem(&pubsub_topic_whitelist_map, &tkey);
    if (policy_ptr) {
        policy = *policy_ptr;
    }

    __u32 sample_rate = 1;
    __u64 suppressed = 0;
    if (!pubsub_eval_obs_sample(&tkey, policy, now_ns, &sample_rate, &suppressed)) {
        return 0;
    }

    __u64 topic_id = 0;
    bpf_probe_read_user(&topic_id, sizeof(topic_id), (const void *)(sub_topic_ptr + PUBSUB_SUB_TOPIC_ID_OFFSET));

    return pubsub_emit_event(
        &pubsub_obs_ringbuf, tp, pid, tid, now_ns,
        PUBSUB_SIDE_DELIVER, PUBSUB_CHAN_OBSERVATION, PUBSUB_ABI_OK,
        tkey.topic, topic_id, dwt_ptr, net_len, (__u32)us_ext_head_len, sample_rate, suppressed
    );
}

char LICENSE[] SEC("license") = "GPL";
