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
	archIndexCacheTTL    = 30 * time.Second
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
	versionID         uint
	dbPtr             uintptr
	productID         uint
	subsystemID       uint64
	hasSubsystem      bool
	category          string
	schemaID          uint64
	hasSchema         bool
	includeDeprecated bool
	excludeMethods    bool
}

type dbProductCacheKey struct {
	versionID uint
	dbPtr     uintptr
	productID uint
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

type archIndexCacheKey struct {
	dbPtr            uintptr
	productID        uint
	loadProcAndOwner bool
}

type cachedArchIndex struct {
	Index     *protodocArchIndex
	ExpiresAt time.Time
}

var (
	docTreeMu    sync.RWMutex
	docTreeCache = make(map[docTreeCacheKey]*CachedDocTree)
	docTreeSF    singleflight.Group

	activeFilesMu    sync.RWMutex
	activeFilesCache = make(map[dbProductCacheKey]map[uint64]*cachedSchemaFiles)

	emptySymMu    sync.RWMutex
	emptySymCache = make(map[dbProductCacheKey]map[uint64]string)

	archIndexMu    sync.RWMutex
	archIndexCache = make(map[archIndexCacheKey]*cachedArchIndex)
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
		productID:         query.ProductID,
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
	key.versionID = models.PoolID(db)
	now := time.Now()

	docTreeMu.RLock()
	if entry, ok := docTreeCache[key]; ok && now.Before(entry.ExpiresAt) {
		docTreeMu.RUnlock()
		return entry, nil
	}
	docTreeMu.RUnlock()

	sfKey := strings.Join([]string{
		stringFromUintptr(dbPtr),
		stringFromUint64(uint64(key.productID)), stringFromUint64(uint64(key.versionID)),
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

func loadCachedActiveFiles(db *gorm.DB, excludeSchemaID uint64, productID ...uint) []*protoregistry.Files {
	if db == nil {
		return nil
	}
	var pid uint
	if len(productID) > 0 {
		pid = productID[0]
	}

	var metaRows []activeFilesRow
	if err := db.Model(&models.ProtoSchema{}).
		Select("id, file_sha256, updated_at").
		Where("product_id = ? AND is_active = ?", pid, true).
		Order("CASE WHEN category = 'BASE_LIB' THEN 0 ELSE 1 END, id ASC").
		Scan(&metaRows).Error; err != nil {
		return nil
	}
	if len(metaRows) == 0 {
		return nil
	}

	bucketKey := dbProductCacheKey{versionID: models.PoolID(db), dbPtr: dbCacheKey(db), productID: pid}
	missingIDs := make([]uint64, 0)
	activeSet := make(map[uint64]struct{}, len(metaRows))

	activeFilesMu.RLock()
	bucket := activeFilesCache[bucketKey]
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
			if activeFilesCache[bucketKey] == nil {
				activeFilesCache[bucketKey] = make(map[uint64]*cachedSchemaFiles, len(metaRows))
			}
			for id, item := range parsed {
				activeFilesCache[bucketKey][id] = item
			}
			for id := range activeFilesCache[bucketKey] {
				if _, stillActive := activeSet[id]; !stillActive {
					delete(activeFilesCache[bucketKey], id)
				}
			}
			activeFilesMu.Unlock()
		}
	} else {
		activeFilesMu.Lock()
		if b := activeFilesCache[bucketKey]; b != nil && len(b) > len(activeSet) {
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
	bucket = activeFilesCache[bucketKey]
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

func isEmptySymbolChecked(db *gorm.DB, schemaID uint64, fileSHA256 string, productID ...uint) bool {
	if db == nil || schemaID == 0 {
		return false
	}
	var pid uint
	if len(productID) > 0 {
		pid = productID[0]
	}
	bk := dbProductCacheKey{versionID: models.PoolID(db), dbPtr: dbCacheKey(db), productID: pid}
	emptySymMu.RLock()
	defer emptySymMu.RUnlock()
	bucket := emptySymCache[bk]
	if bucket == nil {
		return false
	}
	recordedSHA, ok := bucket[schemaID]
	return ok && recordedSHA == fileSHA256
}

func markEmptySymbolChecked(db *gorm.DB, schemaID uint64, fileSHA256 string, productID ...uint) {
	if db == nil || schemaID == 0 {
		return
	}
	var pid uint
	if len(productID) > 0 {
		pid = productID[0]
	}
	bk := dbProductCacheKey{versionID: models.PoolID(db), dbPtr: dbCacheKey(db), productID: pid}
	emptySymMu.Lock()
	defer emptySymMu.Unlock()
	if emptySymCache[bk] == nil {
		emptySymCache[bk] = make(map[uint64]string)
	}
	emptySymCache[bk][schemaID] = fileSHA256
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
		activeFilesCache = make(map[dbProductCacheKey]map[uint64]*cachedSchemaFiles)
		activeFilesMu.Unlock()

		emptySymMu.Lock()
		emptySymCache = make(map[dbProductCacheKey]map[uint64]string)
		emptySymMu.Unlock()

		archIndexMu.Lock()
		archIndexCache = make(map[archIndexCacheKey]*cachedArchIndex)
		archIndexMu.Unlock()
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
	for bk := range activeFilesCache {
		if _, hit := targets[bk.dbPtr]; hit {
			delete(activeFilesCache, bk)
		}
	}
	activeFilesMu.Unlock()

	emptySymMu.Lock()
	for bk := range emptySymCache {
		if _, hit := targets[bk.dbPtr]; hit {
			delete(emptySymCache, bk)
		}
	}
	emptySymMu.Unlock()

	archIndexMu.Lock()
	for k := range archIndexCache {
		if _, hit := targets[k.dbPtr]; hit {
			delete(archIndexCache, k)
		}
	}
	archIndexMu.Unlock()
}

// InvalidateDocCacheForProduct 仅清除指定产品域的活体文档目录树、活跃描述集与空符号缓存，实现跨产品缓存隔离。
func InvalidateDocCacheForProduct(db *gorm.DB, productID uint) {
	if db == nil {
		return
	}
	dbPtr := dbCacheKey(db)
	bk := dbProductCacheKey{dbPtr: dbPtr, productID: productID, versionID: models.PoolID(db)}

	docTreeMu.Lock()
	for k := range docTreeCache {
		if k.dbPtr == dbPtr && k.productID == productID && (bk.versionID == 0 || k.versionID == bk.versionID) {
			delete(docTreeCache, k)
		}
	}
	docTreeMu.Unlock()

	activeFilesMu.Lock()
	delete(activeFilesCache, bk)
	activeFilesMu.Unlock()

	emptySymMu.Lock()
	delete(emptySymCache, bk)
	emptySymMu.Unlock()

	InvalidateArchIndexCacheForProduct(db, productID)
}

// InvalidateArchIndexCacheForProduct 仅清除指定产品域的架构元素/进程绑定缓存。
func InvalidateArchIndexCacheForProduct(db *gorm.DB, productID uint) {
	if db == nil {
		return
	}
	dbPtr := dbCacheKey(db)
	archIndexMu.Lock()
	delete(archIndexCache, archIndexCacheKey{dbPtr: dbPtr, productID: productID, loadProcAndOwner: false})
	delete(archIndexCache, archIndexCacheKey{dbPtr: dbPtr, productID: productID, loadProcAndOwner: true})
	archIndexMu.Unlock()
}

// getCachedProtodocArchIndex 按产品维度缓存架构索引（TTL 30s），避免重复全表扫描。
func getCachedProtodocArchIndex(db *gorm.DB, productID uint, loadProcAndOwner bool) (*protodocArchIndex, error) {
	if db == nil {
		return &protodocArchIndex{
			elemByID:     make(map[uint]models.PlatformArchElement),
			profByElemID: make(map[uint]models.ArchProfile),
			procCodeByEl: make(map[uint]string),
			ownerNameByU: make(map[uint]string),
		}, nil
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}
	dbPtr := dbCacheKey(db)
	key := archIndexCacheKey{dbPtr: dbPtr, productID: productID, loadProcAndOwner: loadProcAndOwner}
	now := time.Now()

	archIndexMu.RLock()
	if entry, ok := archIndexCache[key]; ok && now.Before(entry.ExpiresAt) && entry.Index != nil {
		archIndexMu.RUnlock()
		return entry.Index, nil
	}
	archIndexMu.RUnlock()

	idx, loadErr := loadProtodocArchIndex(db, productID, loadProcAndOwner)
	if loadErr != nil {
		return nil, loadErr
	}
	archIndexMu.Lock()
	archIndexCache[key] = &cachedArchIndex{
		Index:     idx,
		ExpiresAt: time.Now().Add(archIndexCacheTTL),
	}
	archIndexMu.Unlock()
	return idx, nil
}
