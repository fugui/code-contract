//go:build ignore

#include <linux/bpf.h>
#include <linux/types.h>
#include <linux/ptrace.h>
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_endian.h>

#ifndef __TARGET_ARCH_x86
#define __TARGET_ARCH_x86
#endif
#include <bpf/bpf_tracing.h>

#define AF_INET 2
#define IPPROTO_TCP 6
#define TASK_COMM_LEN 16
#define COMM_UID_WILDCARD 0xFFFFFFFFU

#define MODE_RECORDING 0
#define MODE_REPLAY    1

#define STAT_BYPASSED_SELF 0
#define STAT_RINGBUF_DROPS 1
#define STAT_REDIRECTED    2

#define ING_SMALL_CHUNK_SIZE 4096
#define MAX_CHUNK_SIZE 32768
#define MAX_ING_CHUNKS 16
#define MAX_ING_TOTAL_SIZE (MAX_CHUNK_SIZE * MAX_ING_CHUNKS)

typedef struct {
    __u32 agent_pid;
    __u16 proxy_port;
    __u16 mock_port;
} agent_cfg;

typedef struct {
    __u64 session_id;
    __u64 process_id;
    __u16 listen_port;
    __u8 mode;
    __u8 pad;
} target_proc;

typedef struct {
    char comm[TASK_COMM_LEN];
    __u32 uid;
} target_comm_key;

typedef struct {
    __u64 buf_ptr;
    __s32 fd;
    __u8 is_read;
    __u8 pad[3];
} rw_args;

typedef struct {
    __u32 pid;
    __s32 fd;
} pid_fd;

typedef struct {
    __u32 src_ip;
    __u32 dst_ip;
    __u16 src_port;
    __u16 dst_port;
    __u32 conn_seq;
    __u64 stream_off_rx;
    __u64 stream_off_tx;
} conn_tuple;

typedef struct {
    __u64 process_id;
    __u32 dst_ip;
    __u16 dst_port;
    __u16 pad;
} ds_key;

typedef struct {
    __u16 redirect_port;
    __u8 is_replay;
    __u8 pad;
} ds_target;

typedef struct {
    __u64 process_id;
    __u32 pid;
    __u32 orig_ip;
    __u16 orig_port;
    __u16 pad;
} orig_dst;

typedef struct {
    __u32 ip;
    __u16 port;
    __u16 pad;
} client_addr;

typedef struct {
    __u64 session_id;
    __u64 process_id;
    __u32 pid;
    __u8 direction; // 1=INGRESS_REQ, 2=INGRESS_RSP
    __u8 pad[3];
    __u32 src_ip;
    __u32 dst_ip;
    __u16 src_port;
    __u16 dst_port;
    __u32 conn_seq;
    __u64 stream_off;
    __u32 data_len;
    __u8 data[MAX_CHUNK_SIZE];
} ing_data_event;

typedef struct {
    __u64 session_id;
    __u64 process_id;
    __u32 pid;
    __u8 direction; // 1=INGRESS_REQ, 2=INGRESS_RSP
    __u8 pad[3];
    __u32 src_ip;
    __u32 dst_ip;
    __u16 src_port;
    __u16 dst_port;
    __u32 conn_seq;
    __u64 stream_off;
    __u32 data_len;
    __u8 data[ING_SMALL_CHUNK_SIZE];
} ing_small_data_event;

typedef struct {
    __u64 process_id;
    __u32 pid;
    __u32 dst_ip;
    __u16 dst_port;
    __u16 pad;
} conn_observe_event;

#define DRT_HEADER_LEN 40
#define MAX_DRT_CHUNK_SIZE 32768
#define MAX_DRT_CHUNKS 8
#define MAX_DRT_TOTAL_SIZE (MAX_DRT_CHUNK_SIZE * MAX_DRT_CHUNKS)
#define DRT_SOURCE_WRITE_BULK 0
#define DRT_SOURCE_READ       1

typedef struct {
    __u64 handle;
    __u64 buf_ptr;
    __u64 len_ptr;
} drt_read_args;

struct drt_msg_entry {
    __u64 pc_msg;
    __u32 ui_msg_len;
    __u32 ui_reserved;
};

typedef struct {
    __u64 session_id;
    __u64 process_id;
    __u64 timestamp_ns;
    __u64 handle;
    __u32 pid;
    __u32 data_len;
    __u8  is_truncated;
    __u8  chunk_idx;
    __u8  chunk_count;
    __u8  source_kind;
    __u8  hdr40[DRT_HEADER_LEN];
    __u32 orig_len;
    __u32 chunk_seq;
    __u32 tid;
    __u8  data[MAX_DRT_CHUNK_SIZE];
} drt_uprobe_event;

const ing_data_event *__unused_ide __attribute__((unused));
const conn_observe_event *__unused_coe __attribute__((unused));
const drt_uprobe_event *__unused_due __attribute__((unused));
const target_comm_key *__unused_tck __attribute__((unused));

struct trace_event_raw_sys_enter {
    __u64 unused;
    long int id;
    unsigned long args[6];
};

struct trace_event_raw_sys_exit {
    __u64 unused;
    long int id;
    long int ret;
};

// --- BPF Maps ---

struct {
    __uint(type, BPF_MAP_TYPE_ARRAY);
    __uint(max_entries, 1);
    __type(key, __u32);
    __type(value, agent_cfg);
} agent_cfg_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, __u32);
    __type(value, target_proc);
} target_pids_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, target_comm_key);
    __type(value, target_proc);
} target_comms_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 16384);
    __type(key, __u64); // tgid_pid
    __type(value, rw_args);
} active_rw_args_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_LRU_HASH);
    __uint(max_entries, 65536);
    __type(key, pid_fd);
    __type(value, conn_tuple);
} ing_conn_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 4096);
    __type(key, ds_key);
    __type(value, ds_target);
} downstream_rules_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_LRU_HASH);
    __uint(max_entries, 65536);
    __type(key, __u64); // socket cookie
    __type(value, orig_dst);
} cookie_orig_dst_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_LRU_HASH);
    __uint(max_entries, 65536);
    __type(key, client_addr);
    __type(value, orig_dst);
} nat_tuple_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 32 * 1024 * 1024); // 32MB
} ing_ringbuf SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 32 * 1024 * 1024); // 32MB
} drt_ringbuf SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_LRU_HASH);
    __uint(max_entries, 16384);
    __type(key, __u64); // tgid_pid
    __type(value, drt_read_args);
} drt_read_args_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 1024 * 1024); // 1MB
} connect_observe_ringbuf SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
    __uint(max_entries, 8);
    __type(key, __u32);
    __type(value, __u64);
} ebpf_stats_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 64);
    __type(key, __u16); // 宿主机 MQ 数据面网络字节序端口 (32500 + userId)
    __type(value, __u8);
} mq_exempt_ports_map SEC(".maps");

static __always_inline void incr_stat(__u32 idx) {
    __u64 *val = bpf_map_lookup_elem(&ebpf_stats_map, &idx);
    if (val) {
        (*val)++;
    }
}

static __always_inline target_proc *lookup_or_auto_enroll_pid(__u32 pid) {
    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (tp) {
        return tp;
    }

    target_comm_key ckey;
    __builtin_memset(&ckey, 0, sizeof(ckey));
    if (bpf_get_current_comm(&ckey.comm, sizeof(ckey.comm)) < 0) {
        return 0;
    }

    __u32 uid = (__u32)(bpf_get_current_uid_gid() & 0xFFFFFFFFULL);
    ckey.uid = uid;
    tp = bpf_map_lookup_elem(&target_comms_map, &ckey);
    if (!tp) {
        ckey.uid = COMM_UID_WILDCARD;
        tp = bpf_map_lookup_elem(&target_comms_map, &ckey);
    }
    if (!tp) {
        return 0;
    }

    target_proc tp_copy = *tp;
    bpf_map_update_elem(&target_pids_map, &pid, &tp_copy, BPF_NOEXIST);
    target_proc *enrolled = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (enrolled) {
        return enrolled;
    }
    return tp;
}

// --- Programs ---

SEC("cgroup/connect4")
int cros_connect4(struct bpf_sock_addr *ctx) {
    if (ctx->family != AF_INET || (ctx->protocol != IPPROTO_TCP && ctx->protocol != 0)) {
        return 1;
    }

    __u32 zero = 0;
    agent_cfg *cfg = bpf_map_lookup_elem(&agent_cfg_map, &zero);
    if (!cfg) {
        return 1;
    }

    __u32 pid = (__u32)(bpf_get_current_pid_tgid() >> 32);

    // 核心红线 1：Agent 自身进程发起的一切出站连接直接放行，杜绝同机互调死锁
    if (pid == cfg->agent_pid) {
        incr_stat(STAT_BYPASSED_SELF);
        return 1;
    }

    target_proc *tp = lookup_or_auto_enroll_pid(pid);
    if (!tp) {
        return 1; // 非纳管目标进程，原样放行
    }

    // 豁免条件 2：目的端口等于自身非零监听端口 bpf_htons(tp->listen_port)（不限目的 IP，杜绝自连死锁）
    if (tp->listen_port != 0 && ctx->user_port == bpf_htons(tp->listen_port)) {
        return 1;
    }

    // 豁免条件 3：目的为 127.0.0.1:{proxy_port, mock_port} 的连接（杜绝代理自环）
    if (ctx->user_ip4 == bpf_htonl(0x7f000001)) {
        if ((cfg->proxy_port != 0 && ctx->user_port == cfg->proxy_port) ||
            (cfg->mock_port != 0 && ctx->user_port == cfg->mock_port)) {
            return 1;
        }
    }

    // 豁免条件 4 (ADR-42 D2.5)：REPLAY_MOCK 期间放行 SUT 连接租户 Broker MQ 数据面端口 (32500 + userId)
    if (tp->mode == MODE_REPLAY) {
        __u16 dst_port_be = (__u16)ctx->user_port;
        __u8 *mq_exempt = bpf_map_lookup_elem(&mq_exempt_ports_map, &dst_port_be);
        if (mq_exempt && *mq_exempt != 0) {
            return 1;
        }
    }

    // 记录原始目的地址到 cookie_orig_dst_map
    __u64 cookie = bpf_get_socket_cookie(ctx);
    orig_dst od = {
        .process_id = tp->process_id,
        .pid = pid,
        .orig_ip = ctx->user_ip4,
        .orig_port = ctx->user_port,
        .pad = 0,
    };
    bpf_map_update_elem(&cookie_orig_dst_map, &cookie, &od, BPF_ANY);

    // 检查是否命中下游白名单规则（若未命中，仍透明重定向，并异步写 connect_observe_ringbuf 以支撑 F-05 架构未声明调用分析）
    ds_key key = {
        .process_id = tp->process_id,
        .dst_ip = ctx->user_ip4,
        .dst_port = ctx->user_port,
        .pad = 0,
    };
    ds_target *dst = bpf_map_lookup_elem(&downstream_rules_map, &key);
    if (!dst) {
        // 兼容同机通过 127.0.0.1 访问已登记宿主机下游端口
        key.dst_ip = bpf_htonl(0x7f000001);
        dst = bpf_map_lookup_elem(&downstream_rules_map, &key);
    }

    // 未命中下游重定向规则时，仅异步写 connect_observe_ringbuf 观测事件
    if (!dst) {
        conn_observe_event obs = {
            .process_id = tp->process_id,
            .pid = pid,
            .dst_ip = ctx->user_ip4,
            .dst_port = ctx->user_port,
            .pad = 0,
        };
        bpf_ringbuf_output(&connect_observe_ringbuf, &obs, sizeof(obs), 0);
    }

    // 重定向目标地址与端口 (MODE_RECORDING 导向 proxy_port, MODE_REPLAY 导向 mock_port)
    ctx->user_ip4 = bpf_htonl(0x7f000001);
    if (tp->mode == MODE_REPLAY) {
        ctx->user_port = (cfg->mock_port != 0) ? cfg->mock_port : cfg->proxy_port;
    } else {
        ctx->user_port = cfg->proxy_port;
    }
    incr_stat(STAT_REDIRECTED);
    return 1;
}

SEC("sockops")
int cros_sock_ops(struct bpf_sock_ops *skops) {
    if (skops->family != AF_INET) {
        return 1;
    }
    if (skops->op == BPF_SOCK_OPS_ACTIVE_ESTABLISHED_CB) {
        __u64 cookie = bpf_get_socket_cookie(skops);
        orig_dst *od = bpf_map_lookup_elem(&cookie_orig_dst_map, &cookie);
        if (od) {
            client_addr addr = {
                .ip = skops->local_ip4,
                .port = (__u16)skops->local_port,
                .pad = 0,
            };
            bpf_map_update_elem(&nat_tuple_map, &addr, od, BPF_ANY);
            bpf_map_delete_elem(&cookie_orig_dst_map, &cookie);
        }
    }
    return 1;
}

// 系统调用读写参数暂存与事件发送辅助函数
static __always_inline void handle_rw_enter(void *buf, __s32 fd, __u8 is_read) {
    if (fd <= 2) {
        return;
    }
    __u64 tgid_pid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(tgid_pid >> 32);

    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp) {
        return;
    }

    pid_fd pfd = { .pid = pid, .fd = fd };
    conn_tuple *conn = bpf_map_lookup_elem(&ing_conn_map, &pfd);
    if (!conn) {
        return; // 彻底清除 fd > 2 懒插入，未被白名单追踪的连接/文件 fd 零追踪
    }

    rw_args args = {
        .buf_ptr = (__u64)buf,
        .fd = fd,
        .is_read = is_read,
        .pad = {0},
    };
    bpf_map_update_elem(&active_rw_args_map, &tgid_pid, &args, BPF_ANY);
}

static __always_inline void handle_rw_exit(long ret_bytes) {
    __u64 tgid_pid = bpf_get_current_pid_tgid();
    rw_args *args = bpf_map_lookup_elem(&active_rw_args_map, &tgid_pid);
    if (!args) {
        return;
    }

    rw_args saved = *args;
    bpf_map_delete_elem(&active_rw_args_map, &tgid_pid);

    if (ret_bytes <= 0) {
        return;
    }

    __u32 pid = (__u32)(tgid_pid >> 32);
    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp) {
        return;
    }

    pid_fd pfd = { .pid = pid, .fd = saved.fd };
    conn_tuple *conn = bpf_map_lookup_elem(&ing_conn_map, &pfd);
    if (!conn) {
        return;
    }

    __u64 current_off;
    __u8 direction;
    if (saved.is_read) {
        current_off = conn->stream_off_rx;
        conn->stream_off_rx += ret_bytes;
        direction = 1; // INGRESS_REQ
    } else {
        current_off = conn->stream_off_tx;
        conn->stream_off_tx += ret_bytes;
        direction = 2; // INGRESS_RSP
    }

    __u64 session_id = tp->session_id;
    __u64 process_id = tp->process_id;
    __u32 src_ip = conn->src_ip;
    __u32 dst_ip = conn->dst_ip;
    __u16 src_port = conn->src_port;
    __u16 dst_port = conn->dst_port;
    __u32 conn_seq = conn->conn_seq;

    if (ret_bytes <= ING_SMALL_CHUNK_SIZE) {
        ing_small_data_event *sevt = bpf_ringbuf_reserve(&ing_ringbuf, sizeof(*sevt), 0);
        if (!sevt) {
            incr_stat(STAT_RINGBUF_DROPS);
            return;
        }
        __u32 small_len = (__u32)ret_bytes;
        sevt->session_id = session_id;
        sevt->process_id = process_id;
        sevt->pid = pid;
        sevt->direction = direction;
        sevt->pad[0] = 0; sevt->pad[1] = 0; sevt->pad[2] = 0;
        sevt->src_ip = src_ip;
        sevt->dst_ip = dst_ip;
        sevt->src_port = src_port;
        sevt->dst_port = dst_port;
        sevt->conn_seq = conn_seq;
        sevt->stream_off = current_off;
        sevt->data_len = small_len;
        if (small_len == ING_SMALL_CHUNK_SIZE) {
            bpf_probe_read_user(sevt->data, ING_SMALL_CHUNK_SIZE, (void *)saved.buf_ptr);
        } else {
            __u32 bounded_len = small_len & (ING_SMALL_CHUNK_SIZE - 1);
            if (bounded_len > 0) {
                bpf_probe_read_user(sevt->data, bounded_len, (void *)saved.buf_ptr);
            }
        }
        bpf_ringbuf_submit(sevt, 0);
        return;
    }

    __u32 total_to_capture = ret_bytes > MAX_ING_TOTAL_SIZE ? MAX_ING_TOTAL_SIZE : (__u32)ret_bytes;

    #pragma unroll
    for (int i = 0; i < MAX_ING_CHUNKS; i++) {
        __u32 off = (__u32)i * MAX_CHUNK_SIZE;
        if (off >= total_to_capture) {
            break;
        }
        __u32 rem = total_to_capture - off;
        __u32 chunk_len = rem > MAX_CHUNK_SIZE ? MAX_CHUNK_SIZE : rem;

        ing_data_event *evt = bpf_ringbuf_reserve(&ing_ringbuf, sizeof(*evt), 0);
        if (!evt) {
            incr_stat(STAT_RINGBUF_DROPS);
            break;
        }

        evt->session_id = session_id;
        evt->process_id = process_id;
        evt->pid = pid;
        evt->direction = direction;
        evt->pad[0] = 0; evt->pad[1] = 0; evt->pad[2] = 0;
        evt->src_ip = src_ip;
        evt->dst_ip = dst_ip;
        evt->src_port = src_port;
        evt->dst_port = dst_port;
        evt->conn_seq = conn_seq;
        evt->stream_off = current_off + off;
        evt->data_len = chunk_len;

        if (chunk_len == MAX_CHUNK_SIZE) {
            bpf_probe_read_user(evt->data, MAX_CHUNK_SIZE, (void *)(saved.buf_ptr + off));
        } else {
            __u32 bounded_len = chunk_len & (MAX_CHUNK_SIZE - 1);
            if (bounded_len > 0) {
                bpf_probe_read_user(evt->data, bounded_len, (void *)(saved.buf_ptr + off));
            }
        }

        bpf_ringbuf_submit(evt, 0);
    }
}

// Syscall Tracepoints
SEC("tracepoint/syscalls/sys_enter_read")
int trace_sys_enter_read(struct trace_event_raw_sys_enter *ctx) {
    handle_rw_enter((void *)ctx->args[1], (__s32)ctx->args[0], 1);
    return 0;
}

SEC("tracepoint/syscalls/sys_exit_read")
int trace_sys_exit_read(struct trace_event_raw_sys_exit *ctx) {
    handle_rw_exit(ctx->ret);
    return 0;
}

SEC("tracepoint/syscalls/sys_enter_write")
int trace_sys_enter_write(struct trace_event_raw_sys_enter *ctx) {
    handle_rw_enter((void *)ctx->args[1], (__s32)ctx->args[0], 0);
    return 0;
}

SEC("tracepoint/syscalls/sys_exit_write")
int trace_sys_exit_write(struct trace_event_raw_sys_exit *ctx) {
    handle_rw_exit(ctx->ret);
    return 0;
}

SEC("tracepoint/syscalls/sys_enter_recvfrom")
int trace_sys_enter_recvfrom(struct trace_event_raw_sys_enter *ctx) {
    handle_rw_enter((void *)ctx->args[1], (__s32)ctx->args[0], 1);
    return 0;
}

SEC("tracepoint/syscalls/sys_exit_recvfrom")
int trace_sys_exit_recvfrom(struct trace_event_raw_sys_exit *ctx) {
    handle_rw_exit(ctx->ret);
    return 0;
}

SEC("tracepoint/syscalls/sys_enter_sendto")
int trace_sys_enter_sendto(struct trace_event_raw_sys_enter *ctx) {
    handle_rw_enter((void *)ctx->args[1], (__s32)ctx->args[0], 0);
    return 0;
}

SEC("tracepoint/syscalls/sys_exit_sendto")
int trace_sys_exit_sendto(struct trace_event_raw_sys_exit *ctx) {
    handle_rw_exit(ctx->ret);
    return 0;
}

// 目标进程出入连接生命周期追踪
SEC("tracepoint/syscalls/sys_exit_accept4")
int trace_sys_exit_accept4(struct trace_event_raw_sys_exit *ctx) {
    if (ctx->ret <= 0) {
        return 0;
    }
    __u64 tgid_pid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(tgid_pid >> 32);
    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp) {
        return 0;
    }
    pid_fd pfd = { .pid = pid, .fd = (__s32)ctx->ret };
    conn_tuple conn = {
        .src_ip = bpf_htonl(0x7f000001),
        .dst_ip = bpf_htonl(0x7f000001),
        .src_port = 0,
        .dst_port = bpf_htons(tp->listen_port),
        .conn_seq = (__u32)ctx->ret,
        .stream_off_rx = 0,
        .stream_off_tx = 0,
    };
    bpf_map_update_elem(&ing_conn_map, &pfd, &conn, BPF_ANY);
    return 0;
}

SEC("tracepoint/syscalls/sys_exit_accept")
int trace_sys_exit_accept(struct trace_event_raw_sys_exit *ctx) {
    if (ctx->ret <= 0) {
        return 0;
    }
    __u64 tgid_pid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(tgid_pid >> 32);
    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp) {
        return 0;
    }
    pid_fd pfd = { .pid = pid, .fd = (__s32)ctx->ret };
    conn_tuple conn = {
        .src_ip = bpf_htonl(0x7f000001),
        .dst_ip = bpf_htonl(0x7f000001),
        .src_port = 0,
        .dst_port = bpf_htons(tp->listen_port),
        .conn_seq = (__u32)ctx->ret,
        .stream_off_rx = 0,
        .stream_off_tx = 0,
    };
    bpf_map_update_elem(&ing_conn_map, &pfd, &conn, BPF_ANY);
    return 0;
}

SEC("tracepoint/syscalls/sys_enter_close")
int trace_sys_enter_close(struct trace_event_raw_sys_enter *ctx) {
    __u64 tgid_pid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(tgid_pid >> 32);
    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp) {
        return 0;
    }
    pid_fd pfd = { .pid = pid, .fd = (__s32)ctx->args[0] };
    bpf_map_delete_elem(&ing_conn_map, &pfd);
    return 0;
}

// 进程重启热更新 Tracepoint：在 execve 返回业务代码之前 0ms 自动注册新 PID 到 target_pids_map
SEC("tracepoint/sched/sched_process_exec")
int cros_sched_exec(void *ctx) {
    __u32 zero = 0;
    agent_cfg *cfg = bpf_map_lookup_elem(&agent_cfg_map, &zero);
    if (!cfg) {
        return 0;
    }

    __u32 pid = (__u32)(bpf_get_current_pid_tgid() >> 32);
    if (pid == 0 || pid == cfg->agent_pid) {
        return 0;
    }

    (void)lookup_or_auto_enroll_pid(pid);
    return 0;
}

static __always_inline void emit_drt_ringbuf_chunks(
    target_proc *tp,
    __u32 pid,
    __u32 tid,
    __u64 handle,
    __u8 source_kind,
    __u64 hdr_ptr,
    __u32 hdr_len,
    __u64 payload_ptr,
    __u32 payload_len
) {
    if (!tp || payload_len == 0 || payload_ptr == 0) {
        return;
    }

    __u64 ts_ns = bpf_ktime_get_ns();
    __u32 total_to_capture = payload_len > MAX_DRT_TOTAL_SIZE ? MAX_DRT_TOTAL_SIZE : payload_len;
    __u8 is_trunc = payload_len > MAX_DRT_TOTAL_SIZE ? 1 : 0;
    __u8 chunk_count = (__u8)((total_to_capture + MAX_DRT_CHUNK_SIZE - 1) / MAX_DRT_CHUNK_SIZE);

    #pragma unroll
    for (int i = 0; i < MAX_DRT_CHUNKS; i++) {
        __u32 off = (__u32)i * MAX_DRT_CHUNK_SIZE;
        if (off >= total_to_capture) {
            break;
        }
        __u32 rem = total_to_capture - off;
        __u32 chunk_len = rem > MAX_DRT_CHUNK_SIZE ? MAX_DRT_CHUNK_SIZE : rem;

        drt_uprobe_event *evt = bpf_ringbuf_reserve(&drt_ringbuf, sizeof(*evt), 0);
        if (!evt) {
            incr_stat(STAT_RINGBUF_DROPS);
            return;
        }

        evt->session_id = tp->session_id;
        evt->process_id = tp->process_id;
        evt->timestamp_ns = ts_ns;
        evt->handle = handle;
        evt->pid = pid;
        evt->data_len = chunk_len;
        evt->is_truncated = is_trunc;
        evt->chunk_idx = (__u8)i;
        evt->chunk_count = chunk_count;
        evt->source_kind = source_kind;
        evt->orig_len = payload_len;
        evt->chunk_seq = 0;
        evt->tid = tid;

        if (i == 0 && hdr_ptr != 0 && hdr_len >= DRT_HEADER_LEN) {
            bpf_probe_read_user(evt->hdr40, DRT_HEADER_LEN, (void *)hdr_ptr);
        } else {
            __builtin_memset(evt->hdr40, 0, DRT_HEADER_LEN);
        }

        if (chunk_len == MAX_DRT_CHUNK_SIZE) {
            bpf_probe_read_user(evt->data, MAX_DRT_CHUNK_SIZE, (void *)(payload_ptr + off));
        } else {
            __u32 bounded_len = chunk_len & (MAX_DRT_CHUNK_SIZE - 1);
            if (bounded_len > 0) {
                bpf_probe_read_user(evt->data, bounded_len, (void *)(payload_ptr + off));
            }
        }

        bpf_ringbuf_submit(evt, 0);
    }
}

// DRT_WriteBulk Uprobe: dophi_mesh 数据面写侧旁路采集 (ADR-23)
SEC("uprobe/DRT_WriteBulk")
int cros_drt_write_bulk(struct pt_regs *ctx) {
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(pid_tgid >> 32);
    __u32 tid = (__u32)pid_tgid;

    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp || tp->session_id == 0) {
        return 0;
    }

    __u64 handle = (__u64)PT_REGS_PARM1(ctx);
    __u32 msg_num = (__u32)PT_REGS_PARM2(ctx);
    __u64 ast_ptr = (__u64)PT_REGS_PARM3(ctx);

    if (msg_num < 2 || ast_ptr == 0) {
        return 0;
    }

    struct drt_msg_entry entries[2];
    __builtin_memset(&entries, 0, sizeof(entries));
    if (bpf_probe_read_user(&entries, sizeof(entries), (void *)ast_ptr) != 0) {
        return 0;
    }

    __u32 payload_len = entries[1].ui_msg_len;
    __u64 payload_ptr = entries[1].pc_msg;
    if (payload_len == 0 || payload_ptr == 0) {
        return 0;
    }

    emit_drt_ringbuf_chunks(
        tp, pid, tid, handle, DRT_SOURCE_WRITE_BULK,
        entries[0].pc_msg, entries[0].ui_msg_len,
        payload_ptr, payload_len
    );
    return 0;
}

// DRT_ReadNoCheckLen Uprobe/Uretprobe: dophi_mesh 数据面读侧旁路采集 (ADR-23)
SEC("uprobe/DRT_ReadNoCheckLen")
int cros_drt_read_nocheck_enter(struct pt_regs *ctx) {
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    __u32 pid = (__u32)(pid_tgid >> 32);

    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp || tp->session_id == 0) {
        return 0;
    }

    __u64 handle = (__u64)PT_REGS_PARM1(ctx);
    __u64 buf_ptr = (__u64)PT_REGS_PARM2(ctx);
    __u64 len_ptr = (__u64)PT_REGS_PARM3(ctx);
    if (buf_ptr == 0 || len_ptr == 0) {
        return 0;
    }

    drt_read_args args = {
        .handle = handle,
        .buf_ptr = buf_ptr,
        .len_ptr = len_ptr,
    };
    bpf_map_update_elem(&drt_read_args_map, &pid_tgid, &args, BPF_ANY);
    return 0;
}

SEC("uretprobe/DRT_ReadNoCheckLen")
int cros_drt_read_nocheck_ret(struct pt_regs *ctx) {
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    drt_read_args *args = bpf_map_lookup_elem(&drt_read_args_map, &pid_tgid);
    if (!args) {
        return 0;
    }

    __u64 handle = args->handle;
    __u64 buf_ptr = args->buf_ptr;
    __u64 len_ptr = args->len_ptr;
    bpf_map_delete_elem(&drt_read_args_map, &pid_tgid);

    if ((__u32)PT_REGS_RC(ctx) != 0) {
        return 0;
    }

    __u32 pid = (__u32)(pid_tgid >> 32);
    __u32 tid = (__u32)pid_tgid;
    target_proc *tp = bpf_map_lookup_elem(&target_pids_map, &pid);
    if (!tp || tp->session_id == 0) {
        return 0;
    }

    __u32 actual_len = 0;
    if (bpf_probe_read_user(&actual_len, sizeof(actual_len), (void *)len_ptr) != 0) {
        return 0;
    }
    if (actual_len <= DRT_HEADER_LEN) {
        return 0;
    }

    __u32 payload_len = actual_len - DRT_HEADER_LEN;
    emit_drt_ringbuf_chunks(
        tp, pid, tid, handle, DRT_SOURCE_READ,
        buf_ptr, DRT_HEADER_LEN,
        buf_ptr + DRT_HEADER_LEN, payload_len
    );
    return 0;
}

char _license[] SEC("license") = "GPL";
