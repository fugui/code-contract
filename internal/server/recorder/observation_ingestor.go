package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultObsQueueCapacity = 4096
	defaultObsBatchSize     = 64
	defaultObsFlushInterval = 50 * time.Millisecond
)

type obsServerStatKey struct {
	sessionID uint64
	agentID   uint64
	pid       uint32
	topic     string
	side      string
}

type obsServerStat struct {
	queueDrops uint64
	persisted  uint64
}

type obsQueueItem struct {
	record  *models.PubsubObservationRecord
	flushCh chan struct{} // non-nil means flush barrier
}

// ObservationIngestor 负责 0x0A 盲录观测帧的有界异步批量入库 (ADR-46 D2.3)，
// 严禁阻塞 WebSocket 读循环，并精准统计主控异步队列丢弃数与实际落库数。
type ObservationIngestor struct {
	db            *gorm.DB
	pm            *models.PubsubObservationPartitionManager
	queue         chan obsQueueItem
	batchSize     int
	flushInterval time.Duration
	writeDelay    time.Duration // optional test hook for slow DB simulation

	mu       sync.Mutex
	ensuredD map[string]bool
	stats    map[obsServerStatKey]*obsServerStat
	started  bool
	closed   bool
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewObservationIngestor 创建有界异步观测入库器
func NewObservationIngestor(db *gorm.DB, queueCap int) *ObservationIngestor {
	if queueCap <= 0 {
		queueCap = defaultObsQueueCapacity
	}
	ing := &ObservationIngestor{
		db:            db,
		pm:            &models.PubsubObservationPartitionManager{},
		queue:         make(chan obsQueueItem, queueCap),
		batchSize:     defaultObsBatchSize,
		flushInterval: defaultObsFlushInterval,
		ensuredD:      make(map[string]bool),
		stats:         make(map[obsServerStatKey]*obsServerStat),
		stopCh:        make(chan struct{}),
	}
	if db != nil {
		ing.startWorker()
	}
	return ing
}

// SetTestWriteDelay injects artificial DB latency for backpressure verification in tests.
func (i *ObservationIngestor) SetTestWriteDelay(d time.Duration) {
	i.mu.Lock()
	i.writeDelay = d
	i.mu.Unlock()
}

func (i *ObservationIngestor) startWorker() {
	i.mu.Lock()
	if i.started || i.closed {
		i.mu.Unlock()
		return
	}
	i.started = true
	i.mu.Unlock()
	i.wg.Add(1)
	go i.workerLoop()
}

// BuildPubsubObservationRecord 将 0x0A 信封载荷构造为可落库的 PubsubObservationRecord。
// DECODE_FAILED 保留原始未解包字节仅用于 Owner 十六进制查阅，envelope_status 严格保留 DECODE_FAILED，
// 绝不提取关联键或伪造解码结果 (ADR-46 D7.2)。
func BuildPubsubObservationRecord(
	productID uint,
	versionID uint,
	sessionID uint64,
	agentID uint64,
	processID uint64,
	archProcessID uint64,
	frame agentproto.PubsubObservationFrame,
) (*models.PubsubObservationRecord, error) {
	topic := strings.TrimSpace(frame.Topic)
	if topic == "" || len(topic) > models.MaxPubsubTopicLen {
		return nil, errors.New("观测记录 topic 不能为空或超过 63 字节")
	}
	side := strings.ToUpper(strings.TrimSpace(frame.Side))
	if side != models.EventSideDeliver {
		side = models.EventSidePub
	}
	envStatus := strings.ToUpper(strings.TrimSpace(frame.EnvelopeStatus))
	switch envStatus {
	case models.EnvelopeStatusOK, models.EnvelopeStatusEmptyRaw, models.EnvelopeStatusDecodeFailed:
	default:
		envStatus = models.EnvelopeStatusDecodeFailed
	}

	var storedBytes []byte
	switch envStatus {
	case models.EnvelopeStatusOK:
		storedBytes = frame.PayloadBytes
	case models.EnvelopeStatusEmptyRaw:
		storedBytes = nil
	case models.EnvelopeStatusDecodeFailed:
		// Keep raw wire bytes strictly for owner hex diagnostics; CanTrustDecode() returns false!
		storedBytes = frame.RawDataWithTrace
	}
	if storedBytes == nil {
		storedBytes = []byte{}
	}

	shaHex := strings.TrimSpace(frame.PayloadSHA256)
	if shaHex == "" {
		sum := sha256.Sum256(storedBytes)
		shaHex = hex.EncodeToString(sum[:])
	}

	occurredAt := time.Now().UTC()
	if frame.CapturedAtNs >= minValidEventEpochNs {
		occurredAt = time.Unix(0, frame.CapturedAtNs).UTC()
	}

	traceStr, spanStr, fatherStr := "", "", ""
	if envStatus != models.EnvelopeStatusDecodeFailed {
		if frame.TraceID != 0 {
			traceStr = strconv.FormatUint(frame.TraceID, 10)
		}
		if frame.SpanID != 0 {
			spanStr = strconv.FormatUint(frame.SpanID, 10)
		}
		if frame.FatherSpanID != 0 {
			fatherStr = strconv.FormatUint(frame.FatherSpanID, 10)
		}
	}

	if archProcessID == 0 {
		archProcessID = frame.ArchProcessID
	}
	sampleRate := frame.SampleRate
	if sampleRate == 0 {
		sampleRate = 1
	}

	return &models.PubsubObservationRecord{
		OccurredAt:      occurredAt,
		ProductID:       productID,
		VersionID:       versionID,
		AgentID:         agentID,
		SessionID:       sessionID,
		SourceSeq:       frame.SourceSeq,
		ProcessID:       processID,
		ArchProcessID:   archProcessID,
		Side:            side,
		Topic:           topic,
		TopicID:         frame.TopicID,
		PID:             frame.PID,
		UID:             frame.UID,
		ProcessName:     strings.TrimSpace(frame.ProcessName),
		EnvelopeStatus:  envStatus,
		PayloadBytes:    storedBytes,
		PayloadSHA256:   shaHex,
		OrigLen:         frame.OrigLen,
		Truncated:       frame.Truncated,
		TraceID:         traceStr,
		SpanID:          spanStr,
		FatherSpanID:    fatherStr,
		SampleRate:      sampleRate,
		SuppressedCount: frame.SuppressedCount,
	}, nil
}

// EnqueuePayload 解析 0x0A 载荷并执行非阻塞入队（绝不阻塞 WebSocket 读循环）。
func (i *ObservationIngestor) EnqueuePayload(
	productID uint,
	versionID uint,
	sessionID uint64,
	agentID uint64,
	header agentproto.EnvelopeHeader,
	payload []byte,
	archProcessID uint64,
) error {
	if i == nil || i.db == nil {
		return nil
	}
	frame, err := agentproto.DecodePubsubObservationPayload(payload)
	if err != nil {
		return err
	}
	if frame.CapturedAtNs == 0 && header.CapturedAtNs > 0 {
		frame.CapturedAtNs = header.CapturedAtNs
	}
	if frame.PID == 0 {
		frame.PID = header.CapturedPID
	} else if header.CapturedPID != 0 && frame.PID != header.CapturedPID {
		return fmt.Errorf("观测帧 PID(%d) 与信封 CapturedPID(%d) 不一致", frame.PID, header.CapturedPID)
	}
	rec, err := BuildPubsubObservationRecord(productID, versionID, sessionID, agentID, header.ProcessID, archProcessID, frame)
	if err != nil {
		return err
	}
	i.EnqueueRecord(rec)
	return nil
}

// EnqueueRecord 非阻塞投递单条观测记录；队列满时立即丢弃并记入 server_queue_drops。
func (i *ObservationIngestor) EnqueueRecord(rec *models.PubsubObservationRecord) bool {
	if i == nil || rec == nil {
		return false
	}
	i.mu.Lock()
	closed := i.closed
	i.mu.Unlock()
	if closed {
		return false
	}
	select {
	case i.queue <- obsQueueItem{record: rec}:
		return true
	default:
		i.mu.Lock()
		k := obsServerStatKey{sessionID: rec.SessionID, agentID: rec.AgentID, pid: rec.PID, topic: rec.Topic, side: rec.Side}
		st := i.stats[k]
		if st == nil {
			st = &obsServerStat{}
			i.stats[k] = st
		}
		st.queueDrops++
		i.mu.Unlock()
		return false
	}
}

func (i *ObservationIngestor) workerLoop() {
	defer i.wg.Done()
	ticker := time.NewTicker(i.flushInterval)
	defer ticker.Stop()

	batch := make([]*models.PubsubObservationRecord, 0, i.batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		i.writeBatch(batch)
		batch = batch[:0]
	}

	for {
		select {
		case item := <-i.queue:
			if item.flushCh != nil {
				flush()
				close(item.flushCh)
				continue
			}
			if item.record != nil {
				batch = append(batch, item.record)
				if len(batch) >= i.batchSize {
					flush()
				}
			}
		case <-ticker.C:
			flush()
		case <-i.stopCh:
			for {
				select {
				case item := <-i.queue:
					if item.record != nil {
						batch = append(batch, item.record)
						if len(batch) >= i.batchSize {
							flush()
						}
					}
					if item.flushCh != nil {
						flush()
						close(item.flushCh)
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (i *ObservationIngestor) writeBatch(records []*models.PubsubObservationRecord) {
	if i.db == nil || len(records) == 0 {
		return
	}
	i.mu.Lock()
	delay := i.writeDelay
	i.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Ensure daily partitions exist for every distinct day in this batch
	for _, r := range records {
		dayKey := r.OccurredAt.UTC().Format("2006-01-02")
		i.mu.Lock()
		ensured := i.ensuredD[dayKey]
		i.mu.Unlock()
		if !ensured {
			if _, err := i.pm.EnsureDailyPartition(i.db.WithContext(ctx), r.OccurredAt); err == nil {
				i.mu.Lock()
				i.ensuredD[dayKey] = true
				i.mu.Unlock()
			}
		}
	}

	err := i.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(records, i.batchSize).Error
	if err != nil {
		log.Printf("[ObservationIngestor] 批量写入 %d 条观测记录失败: %v", len(records), err)
		i.mu.Lock()
		for _, r := range records {
			k := obsServerStatKey{sessionID: r.SessionID, agentID: r.AgentID, pid: r.PID, topic: r.Topic, side: r.Side}
			st := i.stats[k]
			if st == nil {
				st = &obsServerStat{}
				i.stats[k] = st
			}
			st.queueDrops++
		}
		i.mu.Unlock()
		return
	}

	i.mu.Lock()
	for _, r := range records {
		k := obsServerStatKey{sessionID: r.SessionID, agentID: r.AgentID, pid: r.PID, topic: r.Topic, side: r.Side}
		st := i.stats[k]
		if st == nil {
			st = &obsServerStat{}
			i.stats[k] = st
		}
		st.persisted++
	}
	i.mu.Unlock()
}

// FlushSession 等待所有已入队的观测批次落库完成，并返回该会话的主控队列丢弃数与实际落库数统计，随后清理内存态计数。
func (i *ObservationIngestor) FlushSession(ctx context.Context, sessionID uint64) map[obsServerStatKey]obsServerStat {
	if i == nil {
		return nil
	}
	i.mu.Lock()
	started := i.started
	closed := i.closed
	i.mu.Unlock()

	if started && !closed {
		barrier := make(chan struct{})
		select {
		case i.queue <- obsQueueItem{flushCh: barrier}:
			select {
			case <-barrier:
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
	}

	out := make(map[obsServerStatKey]obsServerStat)
	i.mu.Lock()
	for k, st := range i.stats {
		if k.sessionID == sessionID {
			out[k] = *st
			delete(i.stats, k)
		}
	}
	i.mu.Unlock()
	return out
}

// Close 停止后台异步刷盘协程
func (i *ObservationIngestor) Close() {
	if i == nil {
		return
	}
	i.mu.Lock()
	if i.closed {
		i.mu.Unlock()
		return
	}
	i.closed = true
	close(i.stopCh)
	i.mu.Unlock()
	i.wg.Wait()
}

// MergeObservationSuppressionStats 合并 Agent 上报的 4 层计数与主控的队列丢弃/落库 2 层计数，输出完整六层摘要 (ADR-46 D2)。
func MergeObservationSuppressionStats(
	agentEntries []agentproto.ObservationSuppressionEntry,
	agentTotals []agentproto.ObservationStatsTotals,
	serverStats map[obsServerStatKey]obsServerStat,
) ([]models.ObservationSuppressionEntry, models.ObservationStatsTotals) {
	type mergeKey struct {
		agentID uint64
		pid     uint32
		topic   string
		side    string
	}
	byKey := make(map[mergeKey]*models.ObservationSuppressionEntry)

	for _, e := range agentEntries {
		k := mergeKey{agentID: e.AgentID, pid: e.PID, topic: e.Topic, side: e.Side}
		cur := byKey[k]
		if cur == nil {
			cur = &models.ObservationSuppressionEntry{
				AgentID: e.AgentID,
				PID:     e.PID,
				Topic:   e.Topic,
				Side:    e.Side,
			}
			byKey[k] = cur
		}
		cur.PreSampleHits += e.PreSampleHits
		cur.ActiveSuppressed += e.ActiveSuppressed
		cur.KernelRingbufDrops += e.KernelRingbufDrops
		cur.AgentBufferDrops += e.AgentBufferDrops
		cur.DrainTimeoutDrops += e.DrainTimeoutDrops
		if e.SampledOnlyEstimate || e.ActiveSuppressed > 0 {
			cur.SampledOnlyEstimate = true
		}
	}

	var totalServerDrops, totalPersisted uint64
	for sk, st := range serverStats {
		totalServerDrops += st.queueDrops
		totalPersisted += st.persisted
		k := mergeKey{agentID: sk.agentID, pid: sk.pid, topic: sk.topic, side: sk.side}
		cur := byKey[k]
		if cur == nil {
			cur = &models.ObservationSuppressionEntry{
				AgentID:       sk.agentID,
				PID:           sk.pid,
				Topic:         sk.topic,
				Side:          sk.side,
				PreSampleHits: st.persisted + st.queueDrops,
			}
			byKey[k] = cur
		}
		cur.ServerQueueDrops += st.queueDrops
		cur.PersistedCount += st.persisted
	}

	var totals models.ObservationStatsTotals
	for _, at := range agentTotals {
		totals.PreSampleHits += at.PreSampleHits
		totals.ActiveSuppressed += at.ActiveSuppressed
		totals.KernelRingbufDrops += at.KernelRingbufDrops
		totals.AgentBufferDrops += at.AgentBufferDrops
		totals.DrainTimeoutDrops += at.DrainTimeoutDrops
	}
	totals.ServerQueueDrops = totalServerDrops
	totals.PersistedCount = totalPersisted
	if totals.PreSampleHits < totals.PersistedCount+totals.ServerQueueDrops {
		totals.PreSampleHits = totals.PersistedCount + totals.ServerQueueDrops
	}

	out := make([]models.ObservationSuppressionEntry, 0, len(byKey))
	for _, entry := range byKey {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AgentID != out[j].AgentID {
			return out[i].AgentID < out[j].AgentID
		}
		if out[i].PID != out[j].PID {
			return out[i].PID < out[j].PID
		}
		if out[i].Topic != out[j].Topic {
			return out[i].Topic < out[j].Topic
		}
		return out[i].Side < out[j].Side
	})
	return out, totals
}

// NormalizeAndValidatePromotedTopics 规范化并校验「不降采样」观测主题列表：
// 自动 trim、跳过空串、保留原始大小写、去重，并拦截通配符（*、?）、超长与 NUL 字符。
func NormalizeAndValidatePromotedTopics(topics []string) ([]string, error) {
	clean := make([]string, 0, len(topics))
	seen := make(map[string]bool, len(topics))
	for _, raw := range topics {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if strings.ContainsAny(t, "*?") {
			return nil, fmt.Errorf("topic %q 不支持通配符（*、?），请填写精确 Topic 名称", t)
		}
		if len(t) > models.MaxPubsubTopicLen || strings.ContainsRune(t, 0) {
			return nil, fmt.Errorf("topic %q 长度超过 %d 字节或包含非法 NUL 字符", t, models.MaxPubsubTopicLen)
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		clean = append(clean, t)
	}
	return clean, nil
}

// LoadProductPromotedTopics 读取产品级「下次不降采样」观测主题列表（存于 contract_settings）
func LoadProductPromotedTopics(ctx context.Context, db *gorm.DB, productID uint) []string {
	if db == nil {
		return nil
	}
	key := fmt.Sprintf("pubsub_promoted_topics_p%d", productID)
	var setting models.ModuleSetting
	if err := db.WithContext(ctx).Where("setting_key = ?", key).First(&setting).Error; err != nil {
		return nil
	}
	var topics []string
	if err := json.Unmarshal([]byte(setting.SettingVal), &topics); err != nil {
		return nil
	}
	return topics
}

// SaveProductPromotedTopics 保存产品级「下次不降采样」观测主题列表（仅下次录制生效，ADR-46 D2.1）
func SaveProductPromotedTopics(ctx context.Context, db *gorm.DB, productID uint, topics []string) ([]string, error) {
	if db == nil {
		return nil, errors.New("数据库未就绪")
	}
	clean, err := NormalizeAndValidatePromotedTopics(topics)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("pubsub_promoted_topics_p%d", productID)
	setting := models.ModuleSetting{
		SettingKey: key,
		SettingVal: string(encoded),
		UpdatedAt:  time.Now(),
	}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "setting_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"setting_val", "updated_at"}),
	}).Create(&setting).Error; err != nil {
		return nil, err
	}
	return clean, nil
}
