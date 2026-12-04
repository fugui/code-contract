package protodoc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"

	"code-contract/models"

	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

const (
	docTreeCacheTTL      = 5 * time.Minute
	maxDocTreeCachePerDB = 128
)

// CachedDocTree 活体文档导航树缓存条目（含预序列化 JSON 与 ETag 内容指纹）
type CachedDocTree struct {
	Response  *ProtoDocTreeResponse
	JSONBytes []byte
	ETag      string
	ExpiresAt time.Time
}

type docTreeCacheKey struct {
	dbPtr             uintptr
	subsystemID       uint64
	hasSubsystem      bool
	category          string
	schemaID          uint64
	hasSchema         bool
	includeDeprecated bool
	excludeMethods    bool
}

type cachedSchemaFiles struct {
	FileSHA256    string
	UpdatedAtNano int64
	Files         *protoregistry.Files
}

type activeFilesRow struct {
	ID         uint64    `gorm:"column:id"`
	FileSHA256 string    `gorm:"column:file_sha256"`
	UpdatedAt  time.Time `gorm:"column:updated_at"`
}

var (
	docTreeMu    sync.RWMutex
	docTreeCache = make(map[docTreeCacheKey]*CachedDocTree)
	docTreeSF    singleflight.Group

	activeFilesMu    sync.RWMutex
	activeFilesCache = make(map[uintptr]map[uint64]*cachedSchemaFiles)

	emptySymMu    sync.RWMutex
	emptySymCache = make(map[uintptr]map[uint64]string)
)

func dbCacheKey(db *gorm.DB) uintptr {
	if db == nil {
		return 0
	}
	sqlDB, err := db.DB()
	if err == nil && sqlDB != nil {
		return reflect.ValueOf(sqlDB).Pointer()
	}
	return reflect.ValueOf(db).Pointer()
}

func makeDocTreeCacheKey(dbPtr uintptr, query DocTreeQuery) docTreeCacheKey {
	k := docTreeCacheKey{
		dbPtr:             dbPtr,
		category:          strings.TrimSpace(query.Category),
		includeDeprecated: query.IncludeDeprecated,
		excludeMethods:    query.ExcludeMethods,
	}
	if query.SubsystemID != nil && *query.SubsystemID > 0 {
		k.hasSubsystem = true
		k.subsystemID = *query.SubsystemID
	}
	if query.SchemaID != nil && *query.SchemaID > 0 {
		k.hasSchema = true
		k.schemaID = *query.SchemaID
	}
	return k
}

func computeSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// GetCachedDocTree 获取或构建带内存缓存与 singleflight 防击穿的活体文档导航树
func GetCachedDocTree(db *gorm.DB, query DocTreeQuery) (*CachedDocTree, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}

	trimmedSearch := strings.TrimSpace(query.Search)
	if trimmedSearch != "" {
		resp, err := BuildDocTree(db, query)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		return &CachedDocTree{
			Response:  resp,
			JSONBytes: raw,
			ETag:      computeSHA256Hex(raw),
		}, nil
	}

	dbPtr := dbCacheKey(db)
	key := makeDocTreeCacheKey(dbPtr, query)
	now := time.Now()

	docTreeMu.RLock()
	if entry, ok := docTreeCache[key]; ok && now.Before(entry.ExpiresAt) {
		docTreeMu.RUnlock()
		return entry, nil
	}
	docTreeMu.RUnlock()

	sfKey := strings.Join([]string{
		stringFromUintptr(dbPtr),
		stringFromBool(key.hasSubsystem),
		stringFromUint64(key.subsystemID),
		key.category,
		stringFromBool(key.hasSchema),
		stringFromUint64(key.schemaID),
		stringFromBool(key.includeDeprecated),
		stringFromBool(key.excludeMethods),
	}, "|")

	v, err, _ := docTreeSF.Do(sfKey, func() (interface{}, error) {
		nowInner := time.Now()
		docTreeMu.RLock()
		if entry, ok := docTreeCache[key]; ok && nowInner.Before(entry.ExpiresAt) {
			docTreeMu.RUnlock()
			return entry, nil
		}
		docTreeMu.RUnlock()

		resp, err := BuildDocTree(db, query)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		entry := &CachedDocTree{
			Response:  resp,
			JSONBytes: raw,
			ETag:      computeSHA256Hex(raw),
			ExpiresAt: time.Now().Add(docTreeCacheTTL),
		}

		docTreeMu.Lock()
		evictDocTreeBucketLocked(dbPtr, time.Now())
		docTreeCache[key] = entry
		docTreeMu.Unlock()

		return entry, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*CachedDocTree), nil
}

func evictDocTreeBucketLocked(dbPtr uintptr, now time.Time) {
	countForDB := 0
	for k, v := range docTreeCache {
		if k.dbPtr != dbPtr {
			continue
		}
		if !now.Before(v.ExpiresAt) {
			delete(docTreeCache, k)
			continue
		}
		countForDB++
	}
	if countForDB >= maxDocTreeCachePerDB {
		for k := range docTreeCache {
			if k.dbPtr == dbPtr {
				delete(docTreeCache, k)
			}
		}
	}
}

func stringFromBool(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func stringFromUint64(v uint64) string {
	const digits = "0123456789"
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = digits[v%10]
		v /= 10
	}
	return string(buf[i:])
}

func stringFromUintptr(v uintptr) string {
	return stringFromUint64(uint64(v))
}

func loadCachedActiveFiles(db *gorm.DB, excludeSchemaID uint64) []*protoregistry.Files {
	if db == nil {
		return nil
	}

	var metaRows []activeFilesRow
	if err := db.Model(&models.ProtoSchema{}).
		Select("id, file_sha256, updated_at").
		Where("is_active = ?", true).
		Order("CASE WHEN category = 'BASE_LIB' THEN 0 ELSE 1 END, id ASC").
		Scan(&metaRows).Error; err != nil {
		return nil
	}
	if len(metaRows) == 0 {
		return nil
	}

	dbPtr := dbCacheKey(db)
	missingIDs := make([]uint64, 0)
	activeSet := make(map[uint64]struct{}, len(metaRows))

	activeFilesMu.RLock()
	bucket := activeFilesCache[dbPtr]
	for _, row := range metaRows {
		activeSet[row.ID] = struct{}{}
		if bucket == nil {
			missingIDs = append(missingIDs, row.ID)
			continue
		}
		cached, ok := bucket[row.ID]
		if !ok || cached.FileSHA256 != row.FileSHA256 || cached.UpdatedAtNano != row.UpdatedAt.UnixNano() {
			missingIDs = append(missingIDs, row.ID)
		}
	}
	activeFilesMu.RUnlock()

	if len(missingIDs) > 0 {
		var fetched []models.ProtoSchema
		if err := db.Select("id, file_sha256, updated_at, descriptor_bytes").
			Where("id IN ?", missingIDs).
			Find(&fetched).Error; err == nil {
			parsed := make(map[uint64]*cachedSchemaFiles, len(fetched))
			for _, sc := range fetched {
				if len(sc.DescriptorBytes) == 0 {
					parsed[sc.ID] = &cachedSchemaFiles{
						FileSHA256:    sc.FileSHA256,
						UpdatedAtNano: sc.UpdatedAt.UnixNano(),
						Files:         nil,
					}
					continue
				}
				var fds descriptorpb.FileDescriptorSet
				if err := proto.Unmarshal(sc.DescriptorBytes, &fds); err != nil {
					continue
				}
				if files, err := protodesc.NewFiles(&fds); err == nil {
					parsed[sc.ID] = &cachedSchemaFiles{
						FileSHA256:    sc.FileSHA256,
						UpdatedAtNano: sc.UpdatedAt.UnixNano(),
						Files:         files,
					}
				}
			}

			activeFilesMu.Lock()
			if activeFilesCache[dbPtr] == nil {
				activeFilesCache[dbPtr] = make(map[uint64]*cachedSchemaFiles, len(metaRows))
			}
			for id, item := range parsed {
				activeFilesCache[dbPtr][id] = item
			}
			for id := range activeFilesCache[dbPtr] {
				if _, stillActive := activeSet[id]; !stillActive {
					delete(activeFilesCache[dbPtr], id)
				}
			}
			activeFilesMu.Unlock()
		}
	} else {
		activeFilesMu.Lock()
		if b := activeFilesCache[dbPtr]; b != nil && len(b) > len(activeSet) {
			for id := range b {
				if _, stillActive := activeSet[id]; !stillActive {
					delete(b, id)
				}
			}
		}
		activeFilesMu.Unlock()
	}

	activeFilesMu.RLock()
	defer activeFilesMu.RUnlock()
	bucket = activeFilesCache[dbPtr]
	if len(bucket) == 0 {
		return nil
	}

	out := make([]*protoregistry.Files, 0, len(metaRows))
	for _, row := range metaRows {
		if excludeSchemaID > 0 && row.ID == excludeSchemaID {
			continue
		}
		if item, ok := bucket[row.ID]; ok && item.Files != nil {
			out = append(out, item.Files)
		}
	}
	return out
}

func isEmptySymbolChecked(db *gorm.DB, schemaID uint64, fileSHA256 string) bool {
	if db == nil || schemaID == 0 {
		return false
	}
	dbPtr := dbCacheKey(db)
	emptySymMu.RLock()
	defer emptySymMu.RUnlock()
	bucket := emptySymCache[dbPtr]
	if bucket == nil {
		return false
	}
	recordedSHA, ok := bucket[schemaID]
	return ok && recordedSHA == fileSHA256
}

func markEmptySymbolChecked(db *gorm.DB, schemaID uint64, fileSHA256 string) {
	if db == nil || schemaID == 0 {
		return
	}
	dbPtr := dbCacheKey(db)
	emptySymMu.Lock()
	defer emptySymMu.Unlock()
	if emptySymCache[dbPtr] == nil {
		emptySymCache[dbPtr] = make(map[uint64]string)
	}
	emptySymCache[dbPtr][schemaID] = fileSHA256
}

// InvalidateDocCache 清除活体文档目录树、活跃描述集解析池与空符号检查缓存
func InvalidateDocCache(dbs ...*gorm.DB) {
	clearAll := len(dbs) == 0
	targets := make(map[uintptr]struct{}, len(dbs))
	for _, db := range dbs {
		if db == nil {
			clearAll = true
			break
		}
		targets[dbCacheKey(db)] = struct{}{}
	}

	if clearAll {
		docTreeMu.Lock()
		docTreeCache = make(map[docTreeCacheKey]*CachedDocTree)
		docTreeMu.Unlock()

		activeFilesMu.Lock()
		activeFilesCache = make(map[uintptr]map[uint64]*cachedSchemaFiles)
		activeFilesMu.Unlock()

		emptySymMu.Lock()
		emptySymCache = make(map[uintptr]map[uint64]string)
		emptySymMu.Unlock()
		return
	}

	docTreeMu.Lock()
	for k := range docTreeCache {
		if _, hit := targets[k.dbPtr]; hit {
			delete(docTreeCache, k)
		}
	}
	docTreeMu.Unlock()

	activeFilesMu.Lock()
	for ptr := range targets {
		delete(activeFilesCache, ptr)
	}
	activeFilesMu.Unlock()

	emptySymMu.Lock()
	for ptr := range targets {
		delete(emptySymCache, ptr)
	}
	emptySymMu.Unlock()
}
