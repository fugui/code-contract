---------------------------- MODULE agent_lease ----------------------------
EXTENDS FiniteSets, TLC

CONSTANTS
    Agents,              \* 例如 {a1, a2}
    Sessions,            \* 例如 {s1, s2}
    NONE,                \* 表示“无持有者 / 未挂载探针”
    FencedPurge,         \* BOOLEAN: TRUE=异步 /purge 携带 session_id 做 fencing 校验；FALSE=无条件 PurgeAll（现状）
    CascadeForceUnlock   \* BOOLEAN: TRUE=强解/过期抢占级联失败会话并释放全部 Agent，且 StartCapture 二次核验租约；FALSE=现状

VARIABLES
    sessState,      \* 每个录制会话状态: IDLE / PENDING / RECORDING / FAILED / COMPLETED
    sessAgents,     \* 每个录制会话关联的 Agent 集合 (LeasedAgentIDs)
    leaseHolder,    \* DB 中每台 Agent 当前租约持有者 (Session 或 NONE)
    leaseExpired,   \* DB 中每台 Agent 的租约是否已过 TTL（布尔抽象时钟，避免状态爆炸）
    agentProbe,     \* Agent 本机当前实际挂载探针所属会话 (Session 或 NONE=ARMED/0 uprobe)
    pendingPurge    \* 仍在途的异步 /agent/v1/purge 请求集合（按触发淘汰的 session_id 标记）

vars == <<sessState, sessAgents, leaseHolder, leaseExpired, agentProbe, pendingPurge>>

-----------------------------------------------------------------------------
\* 一、初始状态：所有会话空闲、DB 无租约、所有 Agent 处于 ARMED（0 uprobe）且无在途 /purge
-----------------------------------------------------------------------------
Init ==
    /\ sessState    = [s \in Sessions |-> "IDLE"]
    /\ sessAgents   = [s \in Sessions |-> {}]
    /\ leaseHolder  = [a \in Agents   |-> NONE]
    /\ leaseExpired = [a \in Agents   |-> FALSE]
    /\ agentProbe   = [a \in Agents   |-> NONE]
    /\ pendingPurge = [a \in Agents   |-> {}]

-----------------------------------------------------------------------------
\* 二、状态迁移（逐一映射至真实 Go 代码路径）
-----------------------------------------------------------------------------

\* 1) 发起录制并原子申请租约：
\*    映射 internal/server/recorder/orchestrator.go: StartSession
\*      + internal/server/hub/lease.go: AcquireAgentLeases (L118-L216)
\*    注意：真实代码允许对“已过 TTL 租约”惰性自愈覆盖。
AcquireLease(s, agts) ==
    /\ sessState[s] = "IDLE"
    /\ agts # {}
    /\ \A a \in agts : leaseHolder[a] = NONE \/ leaseExpired[a]
    /\ IF CascadeForceUnlock
       THEN LET oldHolders == { leaseHolder[a] : a \in agts } \ {NONE}
                evictAgents == { a \in Agents : leaseHolder[a] \in oldHolders /\ a \notin agts }
            IN
            /\ sessState'    = [x \in Sessions |->
                                   IF x = s THEN "PENDING"
                                   ELSE IF x \in oldHolders /\ sessState[x] \in {"PENDING", "RECORDING"}
                                        THEN "FAILED"
                                        ELSE sessState[x]]
            /\ sessAgents'   = [sessAgents EXCEPT ![s] = agts]
            /\ leaseHolder'  = [a \in Agents |->
                                   IF a \in agts THEN s
                                   ELSE IF a \in evictAgents THEN NONE
                                   ELSE leaseHolder[a]]
            /\ leaseExpired' = [a \in Agents |->
                                   IF a \in agts \/ a \in evictAgents THEN FALSE
                                   ELSE leaseExpired[a]]
            /\ pendingPurge' = [a \in Agents |->
                                   IF a \in evictAgents /\ leaseHolder[a] # NONE
                                   THEN pendingPurge[a] \cup {leaseHolder[a]}
                                   ELSE pendingPurge[a]]
            /\ UNCHANGED <<agentProbe>>
       ELSE
            \* 现状：惰性覆盖仅替换被申请的 Agent 行，不标记被淘汰会话 FAILED，也不释放其其余 Agent
            /\ sessState'    = [sessState EXCEPT ![s] = "PENDING"]
            /\ sessAgents'   = [sessAgents EXCEPT ![s] = agts]
            /\ leaseHolder'  = [a \in Agents |-> IF a \in agts THEN s ELSE leaseHolder[a]]
            /\ leaseExpired' = [a \in Agents |-> IF a \in agts THEN FALSE ELSE leaseExpired[a]]
            /\ UNCHANGED <<agentProbe, pendingPurge>>

\* 2) 下发采集指令并进入 RECORDING：
\*    映射 internal/server/recorder/orchestrator.go: StartSession (L380-L495)
StartCapture(s) ==
    /\ sessState[s] = "PENDING"
    /\ (CascadeForceUnlock => \A a \in sessAgents[s] : leaseHolder[a] = s /\ ~leaseExpired[a])
    /\ sessState'  = [sessState EXCEPT ![s] = "RECORDING"]
    /\ agentProbe' = [a \in Agents |-> IF a \in sessAgents[s] THEN s ELSE agentProbe[a]]
    /\ UNCHANGED <<sessAgents, leaseHolder, leaseExpired, pendingPurge>>

\* 3) 正常停止录制并释放租约：
\*    映射 internal/server/recorder/orchestrator.go: StopSession
\*      + internal/server/hub/lease.go: ReleaseAgentLeases (L219-L240)
\*      + internal/agent/server/http_server.go: handleStopMonitor (校验 sessionId 一致)
StopSession(s) ==
    /\ sessState[s] = "RECORDING"
    /\ sessState'    = [sessState EXCEPT ![s] = "COMPLETED"]
    /\ leaseHolder'  = [a \in Agents |->
                           IF a \in sessAgents[s] /\ leaseHolder[a] = s
                           THEN NONE ELSE leaseHolder[a]]
    /\ leaseExpired' = [a \in Agents |->
                           IF a \in sessAgents[s] /\ leaseHolder[a] = s
                           THEN FALSE ELSE leaseExpired[a]]
    /\ agentProbe'   = [a \in Agents |->
                           IF a \in sessAgents[s] /\ agentProbe[a] = s
                           THEN NONE ELSE agentProbe[a]]
    /\ UNCHANGED <<sessAgents, pendingPurge>>

\* 4) 租约 TTL 到期：模拟未续约超时
LeaseExpire(a) ==
    /\ leaseHolder[a] # NONE
    /\ ~leaseExpired[a]
    /\ leaseExpired' = [leaseExpired EXCEPT ![a] = TRUE]
    /\ UNCHANGED <<sessState, sessAgents, leaseHolder, agentProbe, pendingPurge>>

\* 5) 管理员强制解约：
\*    映射 internal/server/hub/lease.go: ForceUnlockAgentLease (L242-L298)
ForceUnlock(a) ==
    /\ leaseHolder[a] # NONE
    /\ LET holder == leaseHolder[a] IN
       IF CascadeForceUnlock
       THEN LET allHolderAgents == { x \in Agents : leaseHolder[x] = holder } IN
            /\ leaseHolder'  = [x \in Agents |->
                                   IF x \in allHolderAgents THEN NONE ELSE leaseHolder[x]]
            /\ leaseExpired' = [x \in Agents |->
                                   IF x \in allHolderAgents THEN FALSE ELSE leaseExpired[x]]
            /\ sessState'    = IF sessState[holder] \in {"PENDING", "RECORDING"}
                               THEN [sessState EXCEPT ![holder] = "FAILED"]
                               ELSE sessState
            /\ pendingPurge' = [x \in Agents |->
                                   IF x \in allHolderAgents
                                   THEN pendingPurge[x] \cup {holder}
                                   ELSE pendingPurge[x]]
            /\ UNCHANGED <<sessAgents, agentProbe>>
       ELSE
            \* 现状：仅清空单个 agentID 租约、仅匹配 status = RECORDING（遗漏 PENDING），异步发无 fencing 的 /purge
            /\ leaseHolder'  = [leaseHolder EXCEPT ![a] = NONE]
            /\ leaseExpired' = [leaseExpired EXCEPT ![a] = FALSE]
            /\ sessState'    = IF sessState[holder] = "RECORDING"
                               THEN [sessState EXCEPT ![holder] = "FAILED"]
                               ELSE sessState
            /\ pendingPurge' = [pendingPurge EXCEPT ![a] = pendingPurge[a] \cup {holder}]
            /\ UNCHANGED <<sessAgents, agentProbe>>

\* 6) 异步 /agent/v1/purge 到达 Agent：
\*    映射 internal/agent/server/http_server.go: handlePurge (L1457-L1464)
DeliverAsyncPurge(a, s) ==
    /\ s \in pendingPurge[a]
    /\ pendingPurge' = [pendingPurge EXCEPT ![a] = pendingPurge[a] \ {s}]
    /\ agentProbe'   = IF FencedPurge
                       THEN IF agentProbe[a] = s
                            THEN [agentProbe EXCEPT ![a] = NONE]
                            ELSE agentProbe
                       ELSE [agentProbe EXCEPT ![a] = NONE]
    /\ UNCHANGED <<sessState, sessAgents, leaseHolder, leaseExpired>>

\* 7) 主控重启恢复：
\*    映射 internal/server/recorder/recovery.go: RestoreRecordings (L14-L48)
\*    所有 PENDING 会话、或未完整持有全部非过期租约的 RECORDING 会话标为 FAILED 并释放残留租约
ControlPlaneRestart ==
    LET stillValid(s) ==
            /\ sessState[s] = "RECORDING"
            /\ sessAgents[s] # {}
            /\ \A a \in sessAgents[s] : leaseHolder[a] = s /\ ~leaseExpired[a]
        toFail == { s \in Sessions :
            sessState[s] \in {"PENDING", "RECORDING"} /\ ~stillValid(s) }
    IN
    /\ toFail # {}
    /\ sessState'    = [s \in Sessions |->
                           IF s \in toFail THEN "FAILED" ELSE sessState[s]]
    /\ leaseHolder'  = [a \in Agents |->
                           IF leaseHolder[a] \in toFail THEN NONE ELSE leaseHolder[a]]
    /\ leaseExpired' = [a \in Agents |->
                           IF leaseHolder[a] \in toFail THEN FALSE ELSE leaseExpired[a]]
    /\ UNCHANGED <<sessAgents, agentProbe, pendingPurge>>

\* 8) 心跳握手双向租约对账：
\*    映射 internal/agent/server/http_server.go: handleHandshake (L534-L563)
\*    主控已无有效租约或期望会话与 Agent 本机不一致时，平滑释放残留探针（保留 ARMED）
HandshakeReconcile(a) ==
    /\ agentProbe[a] # NONE
    /\ (leaseHolder[a] = NONE \/ leaseExpired[a] \/ agentProbe[a] # leaseHolder[a])
    /\ agentProbe' = [agentProbe EXCEPT ![a] = NONE]
    /\ UNCHANGED <<sessState, sessAgents, leaseHolder, leaseExpired, pendingPurge>>

\* 9) Agent 失联 5 分钟自洁：对应五出口清理之一
AgentWatchdogPurge(a) ==
    /\ agentProbe[a] # NONE
    /\ (leaseHolder[a] = NONE \/ leaseExpired[a])
    /\ agentProbe' = [agentProbe EXCEPT ![a] = NONE]
    /\ UNCHANGED <<sessState, sessAgents, leaseHolder, leaseExpired, pendingPurge>>

\* 10) 安全终止条件：仅当所有会话终态且无残留租约、无孤儿探针、无在途 /purge 时允许停留（配合 TLC 死锁检测）
Terminating ==
    /\ \A s \in Sessions : sessState[s] \in {"COMPLETED", "FAILED"}
    /\ \A a \in Agents   : leaseHolder[a] = NONE /\ agentProbe[a] = NONE /\ pendingPurge[a] = {}
    /\ UNCHANGED vars

-----------------------------------------------------------------------------
\* 三、并发交错规约
-----------------------------------------------------------------------------
Next ==
    \/ \E s \in Sessions, agts \in SUBSET Agents : AcquireLease(s, agts)
    \/ \E s \in Sessions : StartCapture(s) \/ StopSession(s)
    \/ \E a \in Agents :
           LeaseExpire(a) \/ ForceUnlock(a) \/ HandshakeReconcile(a) \/ AgentWatchdogPurge(a)
    \/ \E a \in Agents, s \in Sessions : DeliverAsyncPurge(a, s)
    \/ ControlPlaneRestart
    \/ Terminating

Spec == Init /\ [][Next]_vars

FairSpec ==
    /\ Spec
    /\ \A a \in Agents : WF_vars(AgentWatchdogPurge(a)) /\ WF_vars(HandshakeReconcile(a))
    /\ \A a \in Agents, s \in Sessions : WF_vars(DeliverAsyncPurge(a, s))

-----------------------------------------------------------------------------
\* 四、不变量（Safety）与活性（Liveness）
-----------------------------------------------------------------------------

TypeOK ==
    /\ sessState    \in [Sessions -> {"IDLE", "PENDING", "RECORDING", "FAILED", "COMPLETED"}]
    /\ sessAgents   \in [Sessions -> SUBSET Agents]
    /\ leaseHolder  \in [Agents   -> Sessions \cup {NONE}]
    /\ leaseExpired \in [Agents   -> BOOLEAN]
    /\ agentProbe   \in [Agents   -> Sessions \cup {NONE}]
    /\ pendingPurge \in [Agents   -> SUBSET Sessions]

\* Safety 1：健康持有有效租约的 RECORDING 会话，其 Agent 探针绝不能被误清或被覆盖
NoStolenProbe ==
    \A s \in Sessions :
        sessState[s] = "RECORDING" =>
            \A a \in sessAgents[s] :
                (leaseHolder[a] = s /\ ~leaseExpired[a]) => agentProbe[a] = s

\* Safety 2：DB 中仍被某会话持有的 Agent 租约，该会话必须处于 PENDING 或 RECORDING（不能已 FAILED/COMPLETED）
LeaseSessionConsistent ==
    \A a \in Agents :
        leaseHolder[a] # NONE => sessState[leaseHolder[a]] \in {"PENDING", "RECORDING"}

\* Liveness：若某 Agent 租约已释放或过期，最终其探针必须被清理（或被新的有效租约合法接管）
EventualProbeCleanup ==
    \A a \in Agents :
        []((leaseHolder[a] = NONE \/ leaseExpired[a]) =>
            <>(agentProbe[a] = NONE \/ (leaseHolder[a] # NONE /\ ~leaseExpired[a])))

=============================================================================
