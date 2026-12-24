package decoder

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	_ "google.golang.org/protobuf/types/known/anypb"
	_ "google.golang.org/protobuf/types/known/durationpb"
	_ "google.golang.org/protobuf/types/known/emptypb"
	_ "google.golang.org/protobuf/types/known/fieldmaskpb"
	_ "google.golang.org/protobuf/types/known/structpb"
	_ "google.golang.org/protobuf/types/known/timestamppb"
	_ "google.golang.org/protobuf/types/known/wrapperspb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	MaxDescriptorFileSize = 16 * 1024 * 1024 // 16MB (16,777,216 Bytes)

	DecodeStatusSuccess         = "SUCCESS"
	DecodeStatusDecodedJSON     = "DECODED_JSON"
	DecodeStatusNoSchemaRawHex  = "NO_SCHEMA_RAW_HEX"
	DecodeStatusDecodeErrRawHex = "DECODE_ERR_RAW_HEX"
	DecodeStatusTruncated       = "TRUNCATED"
	DecodeStatusMngRaw          = "MNG_RAW"
)

var (
	ErrNotImplemented          = errors.New("decoder: not implemented")
	ErrSchemaNotFound          = errors.New("Protobuf 描述集版本不存在")
	ErrInvalidSchemaName       = errors.New("描述集名称不能为空且长度不得超过 128 个字符")
	ErrDescriptorEmpty         = errors.New("上传的 .pb 描述集文件内容为空")
	ErrDescriptorTooLarge      = errors.New("上传的 .pb 描述集文件超过 16MB 大小限制")
	ErrInvalidDescriptorProto  = errors.New("非法的 FileDescriptorSet 二进制结构或缺失 import 依赖")
	ErrSchemaOperationConflict = errors.New("待激活描述集与其他已生效描述集存在接口映射冲突")
	ErrDeleteActiveSchema      = errors.New("当前描述集版本处于生效状态，禁止删除")
	ErrSchemaSourceArchived    = errors.New("历史外部来源描述集已归档，禁止重新激活")
)

// OperationConflictItem 跨描述集激活冲突明细项
type OperationConflictItem struct {
	ServiceName        string `json:"service_name"`
	Operation          string `json:"operation"`
	ConflictSchemaID   uint64 `json:"conflict_schema_id"`
	ConflictSchemaName string `json:"conflict_schema_name"`
	ConflictVersion    int    `json:"conflict_version"`
}

// SchemaConflictError 激活冲突结构化错误 (409 Conflict)
type SchemaConflictError struct {
	Conflicts []OperationConflictItem `json:"conflicts"`
}

func (e *SchemaConflictError) Error() string {
	if len(e.Conflicts) == 0 {
		return ErrSchemaOperationConflict.Error()
	}
	first := e.Conflicts[0]
	return fmt.Sprintf("接口 [%s:%s] 已由生效描述集 [%s v%d] 占用（共 %d 处冲突）",
		first.ServiceName, first.Operation, first.ConflictSchemaName, first.ConflictVersion, len(e.Conflicts))
}

func (e *SchemaConflictError) Unwrap() error {
	return ErrSchemaOperationConflict
}

// BrokenDependentItemDTO 依赖受损/缺失明细项
type BrokenDependentItemDTO struct {
	SchemaID      uint64   `json:"schema_id,omitempty"`
	SchemaName    string   `json:"schema_name"`
	Version       int      `json:"version,omitempty"`
	MissingProtos []string `json:"missing_protos,omitempty"`
	Reason        string   `json:"reason,omitempty"`
}

// SchemaBrokenDependentsError 破坏反向依赖或闭包不全结构化错误 (409 Conflict)
type SchemaBrokenDependentsError struct {
	BrokenDependents []BrokenDependentItemDTO `json:"broken_dependents"`
}

func (e *SchemaBrokenDependentsError) Error() string {
	if len(e.BrokenDependents) == 0 {
		return "存在破坏下游描述集依赖闭包或缺失前置依赖"
	}
	first := e.BrokenDependents[0]
	if first.Reason != "" {
		return fmt.Sprintf("描述集 [%s] 依赖闭包不自洽: %s", first.SchemaName, first.Reason)
	}
	if len(first.MissingProtos) > 0 {
		return fmt.Sprintf("描述集 [%s] 缺失外部依赖文件: %v", first.SchemaName, first.MissingProtos)
	}
	return fmt.Sprintf("描述集 [%s] 依赖闭包不自洽或破坏下游依赖", first.SchemaName)
}

func (e *SchemaBrokenDependentsError) Unwrap() error {
	return ErrInvalidDescriptorProto
}

// CompiledOperation 编译后的单接口动态编解码元数据
type CompiledOperation struct {
	OperationID         uint64
	SchemaID            uint64
	SchemaName          string
	SchemaVersion       int
	ProtoFile           string
	ServiceName         string
	ContractServiceName string
	Operation           string
	ClientStreaming     bool
	ServerStreaming     bool
	ReqDesc             protoreflect.MessageDescriptor
	RspDesc             protoreflect.MessageDescriptor
	DiffIgnorePaths     []string // 方法级忽略规则 (Operation.DiffIgnorePaths)
	ServiceIgnorePaths  []string // 服务级默认忽略规则 (ModuleService.DiffIgnorePaths)
}

// CompiledRegistry 不可变无锁内存注册表快照
type CompiledRegistry struct {
	VersionID              uint
	Fingerprint            string
	Files                  *protoregistry.Files
	SchemaFiles            map[uint64]*protoregistry.Files
	FileClosures           map[string]*protoregistry.Files
	RawFileProtos          map[string]*descriptorpb.FileDescriptorProto
	Operations             map[string]*CompiledOperation // key: serviceName + ":" + operation
	ShortOperations        map[string]*CompiledOperation // key: protoService + ":" + operation（全局唯一短名零配置索引）
	AmbiguousShortOps      map[string]bool               // key: protoService + ":" + operation（多包同名短名歧义屏蔽集合）
	ServiceAliases         map[string]string             // publishedCustomServiceName -> contractServiceName
	ServiceIgnores         map[string][]string           // 运行期发布服务名 -> DiffIgnorePaths 列表
	EventMessagesByKey     map[EventMessageKey]*EventMessageEntry
	EventMessagesByFull    map[string][]*EventMessageEntry
	EventMessagesByFile    map[string][]*EventMessageEntry
	ShortMessages          map[string]*EventMessageEntry
	AmbiguousShortMessages map[string][]*EventMessageEntry
	EventPoolDegraded      bool
	EventFailedFiles       int
}

// UploadSchemaInput 上传或在线直编 .pb 描述集参数
type UploadSchemaInput struct {
	ProductID                  uint
	Name                       string
	Category                   string // BASE_LIB | BUSINESS | GATEWAY
	VersionTag                 string
	FileName                   string
	Description                string
	RawBytes                   []byte
	AutoActivate               bool
	AllowBreaking              bool
	BreakingReason             string
	OperatorID                 uint
	SourceType                 string  // GIT_SYNC | GIT_MR_AUTO | GIT_PIPELINE (UPLOAD_PB / ONLINE_COMPILE 仅作历史只读归档)
	GitRepoID                  *uint64 // M25 Git 仓外键
	SourceBundleID             *uint64 // M25 Monorepo Bundle 外键
	SourceCommitSHA            string
	SourceMRIID                *int
	CompileInputSHA256         string   // M43: 阶段 ④ 拓扑编译输入指纹
	PublishRunID               *uint64  // M43: 阶段 ④ 发布批次 ID
	ExplicitOwnFiles           []string // M22: 非空时仅对该集合自有文件抽取 Operation，跳过全部 external_imports
	AllowSelfContainedExternal bool     // M22: 草稿模式下允许从当前链接产物自带的外部描述符补全静态闭合验证
	BreakingAudit              *BreakingAuditContext
}

// DecodeResult 单次 Payload 动态反序列化结果
type DecodeResult struct {
	DecodeStatus    string  `json:"decode_status"`
	SchemaID        *uint64 `json:"schema_id,omitempty"`
	SchemaVersion   *int    `json:"schema_version,omitempty"`
	SchemaName      string  `json:"schema_name,omitempty"`
	MessageFullName string  `json:"message_full_name,omitempty"`
	JSONBytes       []byte  `json:"json_bytes,omitempty"`
	RawHex          string  `json:"raw_hex,omitempty"`
}

// DecodedFrameResult 单帧完整 CROS RPC 头解析 + Payload 动态解码结果
type DecodedFrameResult struct {
	CommHead    crosrpc.CommHead     `json:"comm_head"`
	ReqHead     *crosrpc.ReqHead     `json:"req_head,omitempty"`
	RspHead     *crosrpc.RspHead     `json:"rsp_head,omitempty"`
	MngHead     *crosrpc.MngHead     `json:"mng_head,omitempty"`
	ExtendHeads []crosrpc.ExtendHead `json:"extend_heads,omitempty"`
	ServiceName string               `json:"service_name"`
	Operation   string               `json:"operation"`
	Payload     []byte               `json:"-"`
	Decode      DecodeResult         `json:"decode"`
}

// Registry 线程安全无锁 Protobuf 描述集与动态解码中心（支持按 product_id 分池隔离）
type Registry struct {
	versioned            bool
	db                   *gorm.DB
	compiled             atomic.Pointer[CompiledRegistry] // product_id == 0 快速镜像，兼容旧调用与测试
	poolsMu              sync.RWMutex
	pools                map[uint]*atomic.Pointer[CompiledRegistry]
	reloadMu             sync.Mutex
	breakingHookMu       sync.RWMutex
	breakingObservedHook func(SchemaBreakingObservation)
}

func (r *Registry) storeCompiledForProduct(productID uint, cr *CompiledRegistry) {
	if r == nil {
		return
	}
	if productID == 0 {
		r.compiled.Store(cr)
	}
	r.poolsMu.Lock()
	if r.pools == nil {
		r.pools = make(map[uint]*atomic.Pointer[CompiledRegistry])
	}
	ptr, ok := r.pools[productID]
	if !ok {
		ptr = &atomic.Pointer[CompiledRegistry]{}
		r.pools[productID] = ptr
	}
	ptr.Store(cr)
	r.poolsMu.Unlock()
}

// CurrentForProduct 对共享入口复核当前默认池，已固定的任务快照始终无锁读取。
func (r *Registry) CurrentForProduct(productID uint) *CompiledRegistry {
	if r == nil {
		return nil
	}
	r.poolsMu.RLock()
	var ptr *atomic.Pointer[CompiledRegistry]
	if r.pools != nil {
		ptr = r.pools[productID]
	}
	r.poolsMu.RUnlock()
	if r.versioned && productID != 0 {
		var v models.ProductVersion
		if err := r.db.Select("id,active_fingerprint").Where("product_id=? AND is_default", productID).Take(&v).Error; err != nil {
			return nil
		}
		if ptr != nil {
			if cached := ptr.Load(); cached != nil && cached.VersionID == v.ID && cached.Fingerprint == v.ActiveFingerprint {
				return cached
			}
		}
		if err := r.ReloadProduct(productID); err != nil {
			return nil
		}
		r.poolsMu.RLock()
		ptr = r.pools[productID]
		r.poolsMu.RUnlock()
	}
	if ptr != nil {
		return ptr.Load()
	}
	if productID == 0 {
		return r.compiled.Load()
	}
	return nil
}

// SetBreakingObservedHook 注册破坏性变更事件事务提交后的异步回调钩子（用于触发 MR 溯源归因等后置处理）。
func (r *Registry) SetBreakingObservedHook(fn func(SchemaBreakingObservation)) {
	if r == nil {
		return
	}
	r.breakingHookMu.Lock()
	r.breakingObservedHook = fn
	r.breakingHookMu.Unlock()
}

func (r *Registry) notifyBreakingObserved(obs SchemaBreakingObservation) {
	if r == nil {
		return
	}
	r.breakingHookMu.RLock()
	fn := r.breakingObservedHook
	r.breakingHookMu.RUnlock()
	if fn != nil {
		fn(obs)
	}
}

// NewRegistry 构造解码器实例并预热编译所有处于激活态的 Schema
func NewRegistry(db *gorm.DB) (*Registry, error) {
	r := &Registry{
		db:        db,
		pools:     make(map[uint]*atomic.Pointer[CompiledRegistry]),
		versioned: db != nil && models.PoolID(db) == 0 && db.Dialector.Name() == "postgres",
	}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// NewRegistryWithCompiled 构建仅含内存编译快照的 Registry（用于单测或无 DB 场景）
func NewRegistryWithCompiled(productID uint, compiled *CompiledRegistry) *Registry {
	r := &Registry{
		pools: make(map[uint]*atomic.Pointer[CompiledRegistry]),
	}
	ptr := &atomic.Pointer[CompiledRegistry]{}
	ptr.Store(compiled)
	r.pools[productID] = ptr
	return r
}

// findWKTFileDescriptor 获取标准库内置 google/protobuf/ Well-Known Type 描述
func findWKTFileDescriptor(path string) *descriptorpb.FileDescriptorProto {
	if strings.HasPrefix(path, "google/protobuf/") {
		if fd, err := protoregistry.GlobalFiles.FindFileByPath(path); err == nil && fd != nil {
			return protodesc.ToFileDescriptorProto(fd)
		}
	}
	return nil
}

// ensureWKTs 递归解析并补全需要的 google/protobuf/ Well-Known Types
func ensureWKTs(filesMap map[string]*descriptorpb.FileDescriptorProto) {
	queue := make([]string, 0)
	for _, f := range filesMap {
		for _, dep := range f.Dependency {
			if strings.HasPrefix(dep, "google/protobuf/") {
				if _, ok := filesMap[dep]; !ok {
					queue = append(queue, dep)
				}
			}
		}
	}
	for len(queue) > 0 {
		dep := queue[0]
		queue = queue[1:]
		if _, ok := filesMap[dep]; ok {
			continue
		}
		if wkt := findWKTFileDescriptor(dep); wkt != nil {
			filesMap[dep] = wkt
			for _, subDep := range wkt.Dependency {
				if strings.HasPrefix(subDep, "google/protobuf/") {
					if _, ok := filesMap[subDep]; !ok {
						queue = append(queue, subDep)
					}
				}
			}
		}
	}
}

// topologicalSortFiles 对 FileDescriptorProto 按 dependency 做 DAG 拓扑排序
func topologicalSortFiles(filesMap map[string]*descriptorpb.FileDescriptorProto) ([]*descriptorpb.FileDescriptorProto, []string, error) {
	ensureWKTs(filesMap)

	var result []*descriptorpb.FileDescriptorProto
	visited := make(map[string]int) // 0: unvisited, 1: visiting, 2: visited
	var missingImports []string

	var visit func(name string)
	visit = func(name string) {
		state := visited[name]
		if state == 2 {
			return
		}
		if state == 1 {
			return
		}

		f, ok := filesMap[name]
		if !ok {
			if wkt := findWKTFileDescriptor(name); wkt != nil {
				filesMap[name] = wkt
				f = wkt
			} else {
				missingImports = append(missingImports, name)
				return
			}
		}

		visited[name] = 1
		for _, dep := range f.Dependency {
			visit(dep)
		}
		visited[name] = 2
		result = append(result, f)
	}

	// 稳定排序文件名遍历
	names := make([]string, 0, len(filesMap))
	for n := range filesMap {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, name := range names {
		if visited[name] == 0 {
			visit(name)
		}
	}

	if len(missingImports) > 0 {
		dedupSet := make(map[string]struct{})
		var dedup []string
		for _, m := range missingImports {
			if _, ok := dedupSet[m]; !ok {
				dedupSet[m] = struct{}{}
				dedup = append(dedup, m)
			}
		}
		return nil, dedup, fmt.Errorf("missing imports: %v", dedup)
	}

	return result, nil, nil
}

// collectDirectedClosureProtos 从 rootNames 出发沿 Dependency 收集有向传递闭包并拓扑排序（用于分闭包隔离构建）。
func collectDirectedClosureProtos(
	rootNames []string,
	globalFilesMap map[string]*descriptorpb.FileDescriptorProto,
) ([]*descriptorpb.FileDescriptorProto, []string, error) {
	subMap := make(map[string]*descriptorpb.FileDescriptorProto)
	q := append([]string(nil), rootNames...)
	seen := make(map[string]bool, len(rootNames))
	var missing []string
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur == "" || seen[cur] {
			continue
		}
		seen[cur] = true
		if strings.HasPrefix(cur, "google/protobuf/") {
			if wkt := findWKTFileDescriptor(cur); wkt != nil {
				subMap[cur] = wkt
				for _, dep := range wkt.Dependency {
					if !seen[dep] {
						q = append(q, dep)
					}
				}
			}
			continue
		}
		f, ok := globalFilesMap[cur]
		if !ok || f == nil {
			missing = append(missing, cur)
			continue
		}
		subMap[cur] = f
		for _, dep := range f.Dependency {
			if !seen[dep] {
				q = append(q, dep)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, missing, fmt.Errorf("missing imports: %v", missing)
	}
	if len(subMap) == 0 {
		return nil, nil, nil
	}
	return topologicalSortFiles(subMap)
}

// buildClosureRegistryForFiles 优先构建 rootNames 的联合反射库；若存在跨无包文件枚举冲突且含多文件，则按单文件有向闭包分别构建。
func buildClosureRegistryForFiles(
	rootNames []string,
	globalFilesMap map[string]*descriptorpb.FileDescriptorProto,
) (whole *protoregistry.Files, perFile map[string]*protoregistry.Files, missing []string, err error) {
	if len(rootNames) == 0 {
		return nil, nil, nil, nil
	}
	sorted, miss, sortErr := collectDirectedClosureProtos(rootNames, globalFilesMap)
	if sortErr != nil {
		return nil, nil, miss, sortErr
	}
	whole, err = protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sorted})
	if err == nil {
		return whole, nil, nil, nil
	}
	if len(rootNames) <= 1 {
		return nil, nil, nil, err
	}

	perFile = make(map[string]*protoregistry.Files, len(rootNames))
	for _, rn := range rootNames {
		sSub, mSub, sErr := collectDirectedClosureProtos([]string{rn}, globalFilesMap)
		if sErr != nil {
			return nil, nil, mSub, sErr
		}
		regSub, rErr := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sSub})
		if rErr != nil {
			return nil, nil, nil, rErr
		}
		perFile[rn] = regSub
	}
	return nil, perFile, nil, nil
}

// BuildPoolFilesFromSchemas 从给定 Schema 集合在内存中构建联合反射文件注册表（不访问数据库）。
func BuildPoolFilesFromSchemas(schemas []models.ProtoSchema) (*protoregistry.Files, error) {
	if len(schemas) == 0 {
		return nil, nil
	}
	filesMap := collectOwnFilesMapFromSchemas(schemas)
	if len(filesMap) == 0 {
		return nil, nil
	}
	sortedFiles, _, err := topologicalSortFiles(filesMap)
	if err != nil {
		return nil, err
	}
	unifiedFiles, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sortedFiles})
	if err != nil {
		return buildBestEffortFiles(sortedFiles), nil
	}
	return unifiedFiles, nil
}

// collectOwnFilesMapFromSchemas 按「普通业务包先、BASE_LIB 高优覆盖」合并各 Schema 自有文件描述符。
func collectOwnFilesMapFromSchemas(schemas []models.ProtoSchema) map[string]*descriptorpb.FileDescriptorProto {
	filesMap := make(map[string]*descriptorpb.FileDescriptorProto)
	mergeByBaseLib := func(wantBaseLib bool) {
		for _, s := range schemas {
			isBase := s.Category == models.ProtoCategoryBaseLib
			if isBase != wantBaseLib || len(s.DescriptorBytes) == 0 {
				continue
			}
			var ownNames []string
			if len(s.ProtoFiles) > 0 {
				_ = json.Unmarshal(s.ProtoFiles, &ownNames)
			}
			ownSet := make(map[string]struct{}, len(ownNames))
			for _, on := range ownNames {
				ownSet[on] = struct{}{}
			}
			var fds descriptorpb.FileDescriptorSet
			if err := proto.Unmarshal(s.DescriptorBytes, &fds); err == nil {
				for _, f := range fds.File {
					if _, isOwn := ownSet[f.GetName()]; isOwn || len(ownSet) == 0 {
						filesMap[f.GetName()] = f
					}
				}
			}
		}
	}
	mergeByBaseLib(false)
	mergeByBaseLib(true)
	return filesMap
}

// buildBestEffortFiles 在全池联合编译存在冲突时，尽最大努力逐文件构建可用的反射注册表。
func buildBestEffortFiles(sortedFiles []*descriptorpb.FileDescriptorProto) *protoregistry.Files {
	reg := &protoregistry.Files{}
	for _, fp := range sortedFiles {
		if fp == nil {
			continue
		}
		if _, err := reg.FindFileByPath(fp.GetName()); err == nil {
			continue
		}
		if fd, err := protodesc.NewFile(fp, reg); err == nil {
			_ = reg.RegisterFile(fd)
		}
	}
	return reg
}

func extractSchemaOwnFileNames(s models.ProtoSchema) []string {
	var ownNames []string
	if len(s.ProtoFiles) > 0 {
		_ = json.Unmarshal(s.ProtoFiles, &ownNames)
	}
	if len(ownNames) == 0 && len(s.DescriptorBytes) > 0 {
		var fds descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(s.DescriptorBytes, &fds); err == nil {
			for _, f := range fds.File {
				if f.GetName() != "" {
					ownNames = append(ownNames, f.GetName())
				}
			}
		}
	}
	return ownNames
}

// extractOperationsFromDescriptor 解析 FileDescriptorSet 提取本包自有服务与方法映射及包含的源文件清单
func extractOperationsFromDescriptor(
	rawBytes []byte,
	category string,
	existingBaseLibProtos []string,
) (*descriptorpb.FileDescriptorSet, []*descriptorpb.FileDescriptorProto, []models.ProtoOperation, []string, []string, error) {
	return extractOperationsFromDescriptorWithOwn(rawBytes, category, existingBaseLibProtos, nil)
}

func extractOperationsFromDescriptorWithOwn(
	rawBytes []byte,
	category string,
	existingBaseLibProtos []string,
	explicitOwnFiles []string,
) (*descriptorpb.FileDescriptorSet, []*descriptorpb.FileDescriptorProto, []models.ProtoOperation, []string, []string, error) {
	if len(rawBytes) == 0 {
		return nil, nil, nil, nil, nil, ErrDescriptorEmpty
	}
	if len(rawBytes) > MaxDescriptorFileSize {
		return nil, nil, nil, nil, nil, ErrDescriptorTooLarge
	}

	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(rawBytes, &fds); err != nil {
		return nil, nil, nil, nil, nil, ErrInvalidDescriptorProto
	}
	if len(fds.File) == 0 || len(fds.ProtoReflect().GetUnknown()) > 0 {
		return nil, nil, nil, nil, nil, ErrInvalidDescriptorProto
	}

	baseLibSet := make(map[string]struct{}, len(existingBaseLibProtos))
	for _, p := range existingBaseLibProtos {
		baseLibSet[p] = struct{}{}
	}
	explicitOwnSet := make(map[string]struct{}, len(explicitOwnFiles))
	for _, p := range explicitOwnFiles {
		explicitOwnSet[p] = struct{}{}
	}

	// 区分自有文件 (own_proto_files) 与外部导入文件：
	// 若传入 explicitOwnFiles（例如 protocompile 产物），严格仅提取自有文件，跳过全部 external_imports（不限于 BASE_LIB）
	var ownFiles []*descriptorpb.FileDescriptorProto
	for _, file := range fds.File {
		fileName := file.GetName()
		if len(explicitOwnSet) > 0 {
			if _, isOwn := explicitOwnSet[fileName]; !isOwn {
				continue
			}
			ownFiles = append(ownFiles, file)
			continue
		}
		if category != models.ProtoCategoryBaseLib {
			if _, isBase := baseLibSet[fileName]; isBase {
				// 已由生效 BASE_LIB 托管，不属于本包自有定义
				continue
			}
		}
		ownFiles = append(ownFiles, file)
	}
	if len(ownFiles) == 0 {
		if len(explicitOwnSet) > 0 {
			return nil, nil, nil, nil, nil, errors.New("编译描述集中未包含任何归属当前包的自有 .proto 文件")
		}
		ownFiles = fds.File
	}

	ownFileNamesSet := make(map[string]struct{}, len(ownFiles))
	protoFiles := make([]string, 0, len(ownFiles))
	for _, file := range ownFiles {
		name := file.GetName()
		ownFileNamesSet[name] = struct{}{}
		protoFiles = append(protoFiles, name)
	}
	sort.Strings(protoFiles)

	// 计算外部依赖 external_imports = 遍历 ownFiles 的 Dependency 中不属于 ownFiles 的项目
	extSet := make(map[string]struct{})
	for _, file := range ownFiles {
		for _, dep := range file.Dependency {
			if _, ok := ownFileNamesSet[dep]; !ok {
				extSet[dep] = struct{}{}
			}
		}
	}
	externalImports := make([]string, 0, len(extSet))
	for dep := range extSet {
		externalImports = append(externalImports, dep)
	}
	sort.Strings(externalImports)

	// 仅从自有文件 ownFiles 中提取 ProtoOperation
	var ops []models.ProtoOperation
	for _, file := range ownFiles {
		pkg := file.GetPackage()
		fileName := file.GetName()
		for _, svc := range file.Service {
			svcName := svc.GetName()
			fullServiceName := svcName
			if pkg != "" {
				fullServiceName = pkg + "." + svcName
			}

			for _, method := range svc.Method {
				opName := method.GetName()
				reqType := strings.TrimPrefix(method.GetInputType(), ".")
				rspType := strings.TrimPrefix(method.GetOutputType(), ".")

				ops = append(ops, models.ProtoOperation{
					ProtoFile:          fileName,
					ProtoPackage:       pkg,
					ProtoService:       svcName,
					ServiceName:        fullServiceName,
					Operation:          opName,
					ReqMessageFullName: reqType,
					RspMessageFullName: rspType,
					DiffIgnorePaths:    datatypes.JSON("[]"),
					ClientStreaming:    method.GetClientStreaming(),
					ServerStreaming:    method.GetServerStreaming(),
					IsActive:           false,
				})
			}
		}
	}

	return &fds, ownFiles, ops, protoFiles, externalImports, nil
}

// Reload 重载全量生效中的描述集，按 product_id 分池构建不可变 CompiledRegistry 快照
func (r *Registry) Reload() error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()

	productIDs := map[uint]struct{}{0: {}}
	var activeSchemas []models.ProtoSchema
	if err := r.db.Select("id, product_id").Where("is_active = true").Find(&activeSchemas).Error; err != nil {
		return err
	}
	for _, s := range activeSchemas {
		productIDs[s.ProductID] = struct{}{}
	}
	var contractPids []uint
	if err := r.db.Model(&models.ServiceContract{}).Distinct("product_id").Pluck("product_id", &contractPids).Error; err == nil {
		for _, pid := range contractPids {
			productIDs[pid] = struct{}{}
		}
	}
	var svcPids []uint
	if err := r.db.Model(&models.ModuleService{}).Distinct("product_id").Pluck("product_id", &svcPids).Error; err == nil {
		for _, pid := range svcPids {
			productIDs[pid] = struct{}{}
		}
	}

	pids := make([]uint, 0, len(productIDs))
	for pid := range productIDs {
		pids = append(pids, pid)
	}
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })

	var firstErr error
	for _, pid := range pids {
		if err := r.reloadProductLocked(pid); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	r.poolsMu.Lock()
	for pid := range r.pools {
		if _, keep := productIDs[pid]; !keep {
			delete(r.pools, pid)
		}
	}
	r.poolsMu.Unlock()

	return firstErr
}

// ReloadProduct 仅重载指定产品的生效描述集池，实现跨产品热更新隔离。
func (r *Registry) ReloadProduct(productID uint) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	return r.reloadProductLocked(productID)
}

// ForVersion 固定单次任务的只读解码器。返回对象不持有事务或旧池的全局缓存。
func (r *Registry) ForVersion(pid, vid uint) (*Registry, error) {
	if r == nil || r.db == nil {
		return nil, models.ErrInvalidVersion
	}
	v, err := models.ResolveProductVersion(r.db, pid, vid, false)
	if err != nil {
		return nil, err
	}
	var snapshot *CompiledRegistry
	err = models.WithPoolSnapshot(r.db, pid, v.ID, func(tx *gorm.DB) error {
		var locked models.ProductVersion
		if err := tx.Raw("SELECT id,active_fingerprint FROM contract_product_versions WHERE id=? AND product_id=?", v.ID, pid).Take(&locked).Error; err != nil {
			return err
		}
		scoped := &Registry{db: tx}
		if err := scoped.loadProduct(pid); err != nil {
			return err
		}
		snapshot = scoped.CurrentForProduct(pid)
		snapshot.VersionID = locked.ID
		snapshot.Fingerprint = locked.ActiveFingerprint
		return nil
	})
	if err != nil {
		return nil, err
	}
	return NewRegistryWithCompiled(pid, snapshot), nil
}

func (r *Registry) reloadProductLocked(productID uint) error {
	if productID != 0 && r.versioned {
		var id uint
		if err := r.db.Model(&models.ProductVersion{}).Where("product_id=? AND is_default", productID).Pluck("id", &id).Error; err != nil {
			return err
		}
		if id == 0 {
			r.storeCompiledForProduct(productID, &CompiledRegistry{})
			return nil
		}
		pool, err := r.ForVersion(productID, id)
		if err != nil {
			return err
		}
		r.storeCompiledForProduct(productID, pool.CurrentForProduct(productID))
		return nil
	}
	return r.loadProduct(productID)
}

func (r *Registry) loadProduct(productID uint) error {
	var activeSchemas []models.ProtoSchema
	if err := r.db.Where("product_id = ? AND is_active = true", productID).Order("id ASC").Find(&activeSchemas).Error; err != nil {
		return err
	}

	opsMap := make(map[string]*CompiledOperation)
	shortOpsMap := make(map[string]*CompiledOperation)
	ambiguousShortOps := make(map[string]bool)

	// 1. 加载多实现服务契约映射，用于构建自定义运行期服务名到 LIB 契约名的别名字典 (ADR-16 v2.0)
	var serviceContracts []models.ServiceContract
	contractNameByID := make(map[uint64]string)
	if err := r.db.Where("product_id = ?", productID).Find(&serviceContracts).Error; err == nil {
		for _, c := range serviceContracts {
			contractNameByID[c.ID] = strings.TrimSpace(c.ServiceName)
		}
	}

	var moduleServices []models.ModuleService
	svcIgnoresMap := make(map[string][]string)
	serviceAliases := make(map[string]string)
	if err := r.db.Where("product_id = ?", productID).Find(&moduleServices).Error; err == nil {
		for _, ms := range moduleServices {
			msName := strings.TrimSpace(ms.ServiceName)
			if msName == "" {
				continue
			}
			if ms.ContractID != nil && *ms.ContractID > 0 {
				if contractSvc, ok := contractNameByID[*ms.ContractID]; ok && contractSvc != "" && msName != contractSvc {
					serviceAliases[msName] = contractSvc
				}
			} else if protoSvc := strings.TrimSpace(ms.ProtoServiceName); protoSvc != "" && msName != protoSvc {
				serviceAliases[msName] = protoSvc
			}
			if len(ms.DiffIgnorePaths) > 0 {
				var paths []string
				if err := json.Unmarshal(ms.DiffIgnorePaths, &paths); err == nil && len(paths) > 0 {
					svcIgnoresMap[msName] = append(svcIgnoresMap[msName], paths...)
				}
			}
		}
	}

	if len(activeSchemas) == 0 {
		r.storeCompiledForProduct(productID, &CompiledRegistry{
			Files:             nil,
			Operations:        opsMap,
			ShortOperations:   shortOpsMap,
			AmbiguousShortOps: ambiguousShortOps,
			ServiceAliases:    serviceAliases,
			ServiceIgnores:    svcIgnoresMap,
		})
		return nil
	}

	// 跨集依赖联合编译：构建 deduplicated filesMap
	// 严格规则：每个 Schema 仅向联合池贡献其自有 ProtoFiles 清单中的文件
	// 优先级：BASE_LIB > 其他 Schema
	filesMap := collectOwnFilesMapFromSchemas(activeSchemas)

	sortedFiles, _, err := topologicalSortFiles(filesMap)
	if err != nil {
		// 若拓扑排序失败，存储空或部分快照
		r.storeCompiledForProduct(productID, &CompiledRegistry{
			Files:             nil,
			Operations:        opsMap,
			ShortOperations:   shortOpsMap,
			AmbiguousShortOps: ambiguousShortOps,
			ServiceAliases:    serviceAliases,
			ServiceIgnores:    svcIgnoresMap,
		})
		return err
	}

	schemaFiles := make(map[uint64]*protoregistry.Files, len(activeSchemas))
	fileClosures := make(map[string]*protoregistry.Files)
	poolDegraded := false
	unifiedFiles, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sortedFiles})
	if err != nil {
		poolDegraded = true
		// 全池合并若因无包文件枚举/符号重定义冲突失败，降级为按 Schema / 单文件有向闭包独立构建反射注册表
		for _, s := range activeSchemas {
			ownNames := extractSchemaOwnFileNames(s)
			whole, perFile, _, cErr := buildClosureRegistryForFiles(ownNames, filesMap)
			if cErr != nil {
				continue
			}
			if whole != nil {
				schemaFiles[s.ID] = whole
			}
			for rn, pf := range perFile {
				if pf != nil {
					fileClosures[rn] = pf
				}
			}
		}
		unifiedFiles = buildBestEffortFiles(sortedFiles)
	}

	// ADR-46 D7.2: 在正常编译与冲突降级两路径下统一构建事件消息索引与短名消歧表
	eventIdx := buildEventMessageIndex(activeSchemas, filesMap, unifiedFiles, poolDegraded)

	for _, s := range activeSchemas {
		var ops []models.ProtoOperation
		if err := r.db.Where("schema_id = ? AND is_active = true", s.ID).Find(&ops).Error; err != nil {
			continue
		}

		for _, op := range ops {
			key := op.ServiceName + ":" + op.Operation
			lookupReg := unifiedFiles
			if op.ProtoFile != "" {
				if fc := fileClosures[op.ProtoFile]; fc != nil {
					lookupReg = fc
				}
			}
			if lookupReg == unifiedFiles && schemaFiles[s.ID] != nil {
				lookupReg = schemaFiles[s.ID]
			}

			var reqDesc, rspDesc protoreflect.MessageDescriptor
			if lookupReg != nil && op.ReqMessageFullName != "" {
				if d, err := lookupReg.FindDescriptorByName(protoreflect.FullName(op.ReqMessageFullName)); err == nil {
					if md, ok := d.(protoreflect.MessageDescriptor); ok {
						reqDesc = md
					}
				}
			}
			if lookupReg != nil && op.RspMessageFullName != "" {
				if d, err := lookupReg.FindDescriptorByName(protoreflect.FullName(op.RspMessageFullName)); err == nil {
					if md, ok := d.(protoreflect.MessageDescriptor); ok {
						rspDesc = md
					}
				}
			}

			var ignorePaths []string
			if len(op.DiffIgnorePaths) > 0 {
				_ = json.Unmarshal(op.DiffIgnorePaths, &ignorePaths)
			}

			compiledOp := &CompiledOperation{
				OperationID:         op.ID,
				SchemaID:            s.ID,
				SchemaName:          s.Name,
				SchemaVersion:       s.Version,
				ProtoFile:           op.ProtoFile,
				ServiceName:         op.ServiceName,
				ContractServiceName: op.ServiceName,
				Operation:           op.Operation,
				ClientStreaming:     op.ClientStreaming,
				ServerStreaming:     op.ServerStreaming,
				ReqDesc:             reqDesc,
				RspDesc:             rspDesc,
				DiffIgnorePaths:     ignorePaths,
				ServiceIgnorePaths:  svcIgnoresMap[op.ServiceName],
			}
			opsMap[key] = compiledOp

			shortSvc := strings.TrimSpace(op.ProtoService)
			if shortSvc == "" {
				if dotIdx := strings.LastIndexByte(op.ServiceName, '.'); dotIdx >= 0 && dotIdx+1 < len(op.ServiceName) {
					shortSvc = op.ServiceName[dotIdx+1:]
				} else {
					shortSvc = op.ServiceName
				}
			}
			if shortSvc != "" && op.Operation != "" {
				shortKey := shortSvc + ":" + op.Operation
				if !ambiguousShortOps[shortKey] {
					if existing, exists := shortOpsMap[shortKey]; exists && existing.ServiceName != op.ServiceName {
						ambiguousShortOps[shortKey] = true
						delete(shortOpsMap, shortKey)
					} else {
						shortOpsMap[shortKey] = compiledOp
					}
				}
			}
		}
	}

	r.storeCompiledForProduct(productID, &CompiledRegistry{
		Files:                  unifiedFiles,
		SchemaFiles:            schemaFiles,
		FileClosures:           fileClosures,
		RawFileProtos:          filesMap,
		Operations:             opsMap,
		ShortOperations:        shortOpsMap,
		AmbiguousShortOps:      ambiguousShortOps,
		ServiceAliases:         serviceAliases,
		ServiceIgnores:         svcIgnoresMap,
		EventMessagesByKey:     eventIdx.byKey,
		EventMessagesByFull:    eventIdx.byFull,
		EventMessagesByFile:    eventIdx.byFile,
		ShortMessages:          eventIdx.shortMessages,
		AmbiguousShortMessages: eventIdx.ambiguousShortMessages,
		EventPoolDegraded:      poolDegraded,
		EventFailedFiles:       eventIdx.failedFiles,
	})
	return nil
}

// CompileTrialPool 针对候选生效池 S_next 执行干跑预编译门禁 (冲突检测 + 依赖闭包自洽性验证)
func (r *Registry) CompileTrialPool(sNext []models.ProtoSchema, sNextOps map[uint64][]models.ProtoOperation) error {
	// 1. 全局方法 (service_name, operation) 唯一性仲裁
	type opEntry struct {
		schemaID   uint64
		schemaName string
		version    int
	}
	opOwners := make(map[string]opEntry)
	var conflicts []OperationConflictItem

	for _, s := range sNext {
		ops, ok := sNextOps[s.ID]
		if !ok {
			var dbOps []models.ProtoOperation
			_ = r.db.Where("schema_id = ?", s.ID).Find(&dbOps).Error
			ops = dbOps
		}

		for _, op := range ops {
			key := op.ServiceName + ":" + op.Operation
			if existing, exists := opOwners[key]; exists {
				conflicts = append(conflicts, OperationConflictItem{
					ServiceName:        op.ServiceName,
					Operation:          op.Operation,
					ConflictSchemaID:   existing.schemaID,
					ConflictSchemaName: existing.schemaName,
					ConflictVersion:    existing.version,
				})
			} else {
				opOwners[key] = opEntry{
					schemaID:   s.ID,
					schemaName: s.Name,
					version:    s.Version,
				}
			}
		}
	}

	if len(conflicts) > 0 {
		return &SchemaConflictError{Conflicts: conflicts}
	}

	// 2. 仅凭 S_next ∪ WKT 执行联合 protodesc.NewFiles 并核验全部 Req/Rsp 可解析
	// 严格规则：每个 Schema 仅向候选池贡献其自有 ProtoFiles 清单中的文件
	filesMap := collectOwnFilesMapFromSchemas(sNext)

	sortedFiles, missingImports, err := topologicalSortFiles(filesMap)
	if err != nil {
		var broken []BrokenDependentItemDTO
		for _, s := range sNext {
			var exts []string
			if len(s.ExternalImports) > 0 {
				_ = json.Unmarshal(s.ExternalImports, &exts)
			}
			var missingForThis []string
			for _, mi := range missingImports {
				for _, ext := range exts {
					if ext == mi {
						missingForThis = append(missingForThis, mi)
					}
				}
			}
			if len(missingForThis) > 0 {
				broken = append(broken, BrokenDependentItemDTO{
					SchemaID:      s.ID,
					SchemaName:    s.Name,
					Version:       s.Version,
					MissingProtos: missingForThis,
					Reason:        fmt.Sprintf("缺失外部导入文件: %v", missingForThis),
				})
			}
		}
		if len(broken) == 0 && len(sNext) > 0 {
			broken = append(broken, BrokenDependentItemDTO{
				SchemaID:      sNext[0].ID,
				SchemaName:    sNext[0].Name,
				Version:       sNext[0].Version,
				MissingProtos: missingImports,
				Reason:        fmt.Sprintf("全局生效池依赖断裂: %v", missingImports),
			})
		}
		return &SchemaBrokenDependentsError{BrokenDependents: broken}
	}

	files, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sortedFiles})
	var (
		schemaWhole   map[uint64]*protoregistry.Files
		schemaPerFile map[uint64]map[string]*protoregistry.Files
	)
	if err != nil {
		// 全池合并失败时，按每个候选 Schema 自有文件的有向传递闭包独立校验，兼容无包枚举隔离但严拦截同闭包真冲突
		schemaWhole = make(map[uint64]*protoregistry.Files, len(sNext))
		schemaPerFile = make(map[uint64]map[string]*protoregistry.Files, len(sNext))
		for _, s := range sNext {
			ownNames := extractSchemaOwnFileNames(s)
			whole, perFile, miss, cErr := buildClosureRegistryForFiles(ownNames, filesMap)
			if cErr != nil {
				return &SchemaBrokenDependentsError{BrokenDependents: []BrokenDependentItemDTO{{
					SchemaID:      s.ID,
					SchemaName:    s.Name,
					Version:       s.Version,
					MissingProtos: miss,
					Reason:        fmt.Sprintf("联合编译失败: %v", cErr),
				}}}
			}
			if whole != nil {
				schemaWhole[s.ID] = whole
			}
			if len(perFile) > 0 {
				schemaPerFile[s.ID] = perFile
			}
		}
	}

	// 校验全部方法请求/应答 Message 可解析
	var brokenResolutions []BrokenDependentItemDTO
	for _, s := range sNext {
		ops, ok := sNextOps[s.ID]
		if !ok {
			var dbOps []models.ProtoOperation
			_ = r.db.Where("schema_id = ?", s.ID).Find(&dbOps).Error
			ops = dbOps
		}

		for _, op := range ops {
			lookupFiles := files
			if lookupFiles == nil {
				if pfMap := schemaPerFile[s.ID]; pfMap != nil && op.ProtoFile != "" {
					lookupFiles = pfMap[op.ProtoFile]
				}
				if lookupFiles == nil {
					lookupFiles = schemaWhole[s.ID]
				}
				if lookupFiles == nil && len(schemaPerFile[s.ID]) > 0 {
					for _, pf := range schemaPerFile[s.ID] {
						lookupFiles = pf
						break
					}
				}
			}
			if lookupFiles == nil {
				brokenResolutions = append(brokenResolutions, BrokenDependentItemDTO{
					SchemaID:   s.ID,
					SchemaName: s.Name,
					Version:    s.Version,
					Reason:     "无法构建有效的类型反射闭包",
				})
				break
			}
			if op.ReqMessageFullName != "" {
				if d, err := lookupFiles.FindDescriptorByName(protoreflect.FullName(op.ReqMessageFullName)); err != nil || d == nil {
					brokenResolutions = append(brokenResolutions, BrokenDependentItemDTO{
						SchemaID:   s.ID,
						SchemaName: s.Name,
						Version:    s.Version,
						Reason:     fmt.Sprintf("无法解析请求消息 [%s]", op.ReqMessageFullName),
					})
					break
				}
			}
			if op.RspMessageFullName != "" {
				if d, err := lookupFiles.FindDescriptorByName(protoreflect.FullName(op.RspMessageFullName)); err != nil || d == nil {
					brokenResolutions = append(brokenResolutions, BrokenDependentItemDTO{
						SchemaID:   s.ID,
						SchemaName: s.Name,
						Version:    s.Version,
						Reason:     fmt.Sprintf("无法解析应答消息 [%s]", op.RspMessageFullName),
					})
					break
				}
			}
		}
	}

	if len(brokenResolutions) > 0 {
		return &SchemaBrokenDependentsError{BrokenDependents: brokenResolutions}
	}

	return nil
}

// fetchBaseLibProtoFiles 获取已知 BASE_LIB 的所有 proto 文件列表（按 product_id 隔离）
func (r *Registry) fetchBaseLibProtoFiles(tx *gorm.DB, productID uint, activeOnly bool) []string {
	var schemas []models.ProtoSchema
	q := tx.Model(&models.ProtoSchema{}).Where("product_id = ? AND category = ?", productID, models.ProtoCategoryBaseLib)
	if activeOnly {
		q = q.Where("is_active = true")
	}
	_ = q.Find(&schemas).Error

	var res []string
	for _, s := range schemas {
		if len(s.ProtoFiles) > 0 {
			var files []string
			if err := json.Unmarshal(s.ProtoFiles, &files); err == nil {
				res = append(res, files...)
			}
		}
	}
	return res
}

type schemaSnapshotRow struct {
	ID         uint64
	Name       string
	Version    int
	Category   string
	IsActive   bool
	FileSHA256 string
}

type preparedUploadSchema struct {
	nextVer        int
	ownFiles       []*descriptorpb.FileDescriptorProto
	schema         models.ProtoSchema
	ops            []models.ProtoOperation
	inheritedCount int
	hasActivePrev  bool
	activePrev     models.ProtoSchema
	breakingRules  []BreakingRuleViolation
}

func productRegistryLock(tx *gorm.DB, productID uint) error {
	lockKey := fmt.Sprintf("contract_proto_schema_registry:%d", productID)
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
		return fmt.Errorf("获取描述集事务咨询锁失败: %w", err)
	}
	return nil
}

func lookupSchemaProductID(db *gorm.DB, schemaID uint64) (uint, error) {
	var row struct {
		ProductID uint
	}
	if err := db.Model(&models.ProtoSchema{}).Select("product_id").Where("id = ?", schemaID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrSchemaNotFound
		}
		return 0, err
	}
	return row.ProductID, nil
}

func preloadSchemaOpsMap(db *gorm.DB, schemas []models.ProtoSchema) map[uint64][]models.ProtoOperation {
	out := make(map[uint64][]models.ProtoOperation, len(schemas))
	if len(schemas) == 0 {
		return out
	}
	ids := make([]uint64, 0, len(schemas))
	for _, s := range schemas {
		if s.ID > 0 {
			ids = append(ids, s.ID)
			out[s.ID] = nil
		}
	}
	if len(ids) == 0 {
		return out
	}
	var allOps []models.ProtoOperation
	_ = db.Where("schema_id IN ?", ids).Find(&allOps).Error
	for _, op := range allOps {
		out[op.SchemaID] = append(out[op.SchemaID], op)
	}
	return out
}

func schemaPoolSnapshotDigest(db *gorm.DB, productID uint, schemaName string) (string, int, error) {
	var rows []schemaSnapshotRow
	if err := db.Model(&models.ProtoSchema{}).
		Select("id, name, version, category, is_active, file_sha256").
		Where("product_id = ? AND (is_active = true OR category = ? OR name = ?)", productID, models.ProtoCategoryBaseLib, schemaName).
		Order("id ASC").
		Scan(&rows).Error; err != nil {
		return "", 1, err
	}
	maxVer := 0
	var b strings.Builder
	for _, r := range rows {
		if r.Name == schemaName && r.Version > maxVer {
			maxVer = r.Version
		}
		fmt.Fprintf(&b, "%d:%s:%d:%s:%t:%s;", r.ID, r.Name, r.Version, r.Category, r.IsActive, r.FileSHA256)
	}
	return b.String(), maxVer + 1, nil
}

func (r *Registry) prepareUploadSchema(
	db *gorm.DB,
	in UploadSchemaInput,
	name, category, cleanFileName, fileSHA256 string,
	nextVer int,
) (*preparedUploadSchema, error) {
	// 收集可用 BASE_LIB proto files
	existingBaseProtos := r.fetchBaseLibProtoFiles(db, in.ProductID, in.AutoActivate)
	if !in.AutoActivate {
		// 草稿模式允许借用未激活的最新 BASE_LIB
		existingBaseProtos = r.fetchBaseLibProtoFiles(db, in.ProductID, false)
	}

	fdsParsed, ownFiles, ops, protoFiles, externalImports, err := extractOperationsFromDescriptorWithOwn(
		in.RawBytes,
		category,
		existingBaseProtos,
		in.ExplicitOwnFiles,
	)
	if err != nil {
		return nil, err
	}

	// 静态合法性/外部依赖闭包预检
	filesMap := make(map[string]*descriptorpb.FileDescriptorProto)
	for _, f := range ownFiles {
		filesMap[f.GetName()] = f
	}

	// 仅从可用描述集中寻找当前 Schema 所需的外部依赖 (externalImports)
	needed := make(map[string]struct{}, len(externalImports))
	for _, ext := range externalImports {
		if !strings.HasPrefix(ext, "google/protobuf/") {
			needed[ext] = struct{}{}
		}
	}

	if len(needed) > 0 {
		var availSchemas []models.ProtoSchema
		q := db.Model(&models.ProtoSchema{}).Where("product_id = ? AND is_active = true", in.ProductID)
		if !in.AutoActivate {
			q = db.Model(&models.ProtoSchema{}).Where("product_id = ? AND (is_active = true OR category = ?)", in.ProductID, models.ProtoCategoryBaseLib)
		}
		_ = q.Find(&availSchemas).Error

		// 修复多跳外部传递依赖顺序问题 (e.g. A <- B <- C): 迭代收敛直至全部 needed 闭包解析完毕
		for progress := true; progress; {
			progress = false
			for _, as := range availSchemas {
				if len(as.DescriptorBytes) == 0 {
					continue
				}
				var fds descriptorpb.FileDescriptorSet
				if err := proto.Unmarshal(as.DescriptorBytes, &fds); err == nil {
					for _, f := range fds.File {
						if _, isNeeded := needed[f.GetName()]; isNeeded {
							if _, ok := filesMap[f.GetName()]; !ok {
								filesMap[f.GetName()] = f
								progress = true
								for _, dep := range f.Dependency {
									if _, inMap := filesMap[dep]; !inMap && !strings.HasPrefix(dep, "google/protobuf/") {
										needed[dep] = struct{}{}
									}
								}
							}
						}
					}
				}
			}
		}

		// 若允许自包含外部描述（如 Tier 2 ProtoSourceProvider 预供源的草稿模式），补全仍未命中的依赖描述符
		if in.AllowSelfContainedExternal && fdsParsed != nil {
			for progress := true; progress; {
				progress = false
				for _, f := range fdsParsed.File {
					if _, isNeeded := needed[f.GetName()]; isNeeded {
						if _, ok := filesMap[f.GetName()]; !ok {
							filesMap[f.GetName()] = f
							progress = true
							for _, dep := range f.Dependency {
								if _, inMap := filesMap[dep]; !inMap && !strings.HasPrefix(dep, "google/protobuf/") {
									needed[dep] = struct{}{}
								}
							}
						}
					}
				}
			}
		}
	}

	sortedFiles, missingImports, err := topologicalSortFiles(filesMap)
	if err != nil {
		return nil, &SchemaBrokenDependentsError{BrokenDependents: []BrokenDependentItemDTO{{
			SchemaName:    name,
			Version:       nextVer,
			MissingProtos: missingImports,
			Reason:        fmt.Sprintf("缺失外部依赖: %v", missingImports),
		}}}
	}
	if _, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sortedFiles}); err != nil {
		if len(protoFiles) > 1 {
			if _, _, _, cErr := buildClosureRegistryForFiles(protoFiles, filesMap); cErr == nil {
				err = nil
			}
		}
		if err != nil {
			return nil, fmt.Errorf("静态构建描述集类型库失败: %w", err)
		}
	}

	// 同产品同名新版本 DiffIgnorePaths 前向自动继承
	prevIgnoreMap := make(map[string]datatypes.JSON)
	if nextVer > 1 {
		var prevSchema models.ProtoSchema
		// 优先读取同名已生效版本，否则取最大历史版本
		err := db.Where("product_id = ? AND name = ? AND is_active = true", in.ProductID, name).First(&prevSchema).Error
		if err != nil {
			_ = db.Where("product_id = ? AND name = ? AND version < ?", in.ProductID, name, nextVer).Order("version DESC").First(&prevSchema).Error
		}
		if prevSchema.ID > 0 {
			var prevOps []models.ProtoOperation
			_ = db.Where("schema_id = ?", prevSchema.ID).Find(&prevOps).Error
			for _, pop := range prevOps {
				if len(pop.DiffIgnorePaths) > 0 && string(pop.DiffIgnorePaths) != "[]" {
					prevIgnoreMap[pop.ServiceName+":"+pop.Operation] = pop.DiffIgnorePaths
				}
			}
		}
	}

	protoFilesBytes, _ := json.Marshal(protoFiles)
	extImportsBytes, _ := json.Marshal(externalImports)

	// 计算导出的 ServiceCount
	svcSet := make(map[string]struct{})
	for _, op := range ops {
		svcSet[op.ServiceName] = struct{}{}
	}

	sourceType := in.SourceType
	if sourceType == "" {
		sourceType = models.ProtoSourceUploadPB
	}

	schema := models.ProtoSchema{
		ProductID:          in.ProductID,
		Name:               name,
		Version:            nextVer,
		VersionTag:         in.VersionTag,
		Category:           category,
		SourceType:         sourceType,
		GitRepoID:          in.GitRepoID,
		SourceBundleID:     in.SourceBundleID,
		SourceCommitSHA:    in.SourceCommitSHA,
		SourceMRIID:        in.SourceMRIID,
		CompileInputSHA256: in.CompileInputSHA256,
		PublishRunID:       in.PublishRunID,
		FileName:           cleanFileName,
		FileSHA256:         fileSHA256,
		FileSize:           len(in.RawBytes),
		DescriptorBytes:    in.RawBytes,
		IsActive:           false,
		ProtoFileCount:     len(protoFiles),
		ServiceCount:       len(svcSet),
		OperationCount:     len(ops),
		ProtoFiles:         datatypes.JSON(protoFilesBytes),
		ExternalImports:    datatypes.JSON(extImportsBytes),
		Description:        in.Description,
		CreatedBy:          in.OperatorID,
	}

	inheritedCount := 0
	preparedOps := make([]models.ProtoOperation, len(ops))
	for i, op := range ops {
		op.ProductID = in.ProductID
		op.IsActive = false
		key := op.ServiceName + ":" + op.Operation
		if inherited, ok := prevIgnoreMap[key]; ok {
			op.DiffIgnorePaths = inherited
			inheritedCount++
		}
		preparedOps[i] = op
	}

	prep := &preparedUploadSchema{
		nextVer:        nextVer,
		ownFiles:       ownFiles,
		schema:         schema,
		ops:            preparedOps,
		inheritedCount: inheritedCount,
	}

	if in.AutoActivate {
		var activeSchema models.ProtoSchema
		if err := db.Where("product_id = ? AND name = ? AND is_active = true", in.ProductID, name).First(&activeSchema).Error; err == nil {
			prep.hasActivePrev = true
			prep.activePrev = activeSchema
			if activeOwn, err := ExtractOwnFilesFromSchema(&activeSchema); err == nil {
				prep.breakingRules = DetectBreakingChanges(activeOwn, ownFiles)
			}
		}

		var activeSchemas []models.ProtoSchema
		_ = db.Where("product_id = ? AND is_active = true AND name != ?", in.ProductID, name).Find(&activeSchemas).Error
		sNext := append(activeSchemas, schema)
		sNextOps := preloadSchemaOpsMap(db, activeSchemas)
		sNextOps[schema.ID] = preparedOps

		if err := r.CompileTrialPool(sNext, sNextOps); err != nil {
			return nil, err
		}
	}

	return prep, nil
}

// UploadSchema 上传并持久化 .pb 描述集
func (r *Registry) UploadSchema(in UploadSchemaInput) (*models.ProtoSchema, []models.ProtoOperation, int, error) {
	name := strings.TrimSpace(in.Name)
	runeCount := utf8.RuneCountInString(name)
	if runeCount == 0 || runeCount > 128 {
		return nil, nil, 0, ErrInvalidSchemaName
	}
	if len(in.RawBytes) == 0 {
		return nil, nil, 0, ErrDescriptorEmpty
	}
	if len(in.RawBytes) > MaxDescriptorFileSize {
		return nil, nil, 0, ErrDescriptorTooLarge
	}

	category := in.Category
	if category == "" {
		category = models.ProtoCategoryBusiness
	}
	if category != models.ProtoCategoryBaseLib && category != models.ProtoCategoryBusiness && category != models.ProtoCategoryGateway {
		return nil, nil, 0, errors.New("非法的 category 分类，仅支持 BASE_LIB, BUSINESS, GATEWAY")
	}

	cleanFileName := filepath.Base(in.FileName)
	if cleanFileName == "" || cleanFileName == "." {
		cleanFileName = name + ".pb"
	}

	shaBytes := sha256.Sum256(in.RawBytes)
	fileSHA256 := hex.EncodeToString(shaBytes[:])

	// 锁外预编译与试跑校验，避免持咨询锁期间执行 CPU 密集的 Proto 解析与反射校验
	preSnapKey, preNextVer, err := schemaPoolSnapshotDigest(r.db, in.ProductID, name)
	if err != nil {
		return nil, nil, 0, err
	}
	prep, err := r.prepareUploadSchema(r.db, in, name, category, cleanFileName, fileSHA256, preNextVer)
	if err != nil {
		return nil, nil, 0, err
	}

	var schema models.ProtoSchema
	var insertedOps []models.ProtoOperation
	inheritedOpCount := 0
	var observedBreaking *SchemaBreakingObservation

	err = r.db.Transaction(func(tx *gorm.DB) error {
		// 获取按 product_id 分片的 PostgreSQL 事务级咨询锁防并发竞争
		if err := productRegistryLock(tx, in.ProductID); err != nil {
			return err
		}

		// 若持锁前同产品描述集发生并发变更，则在锁内重算一次确保线性一致性
		curSnapKey, curNextVer, snapErr := schemaPoolSnapshotDigest(tx, in.ProductID, name)
		if snapErr != nil {
			return snapErr
		}
		if curSnapKey != preSnapKey {
			prep, snapErr = r.prepareUploadSchema(tx, in, name, category, cleanFileName, fileSHA256, curNextVer)
			if snapErr != nil {
				return snapErr
			}
		}

		schema = prep.schema
		inheritedOpCount = prep.inheritedCount
		if err := tx.Create(&schema).Error; err != nil {
			return err
		}

		insertedOps = make([]models.ProtoOperation, len(prep.ops))
		copy(insertedOps, prep.ops)
		for i := range insertedOps {
			insertedOps[i].SchemaID = schema.ID
		}
		if len(insertedOps) > 0 {
			if err := tx.CreateInBatches(&insertedOps, 200).Error; err != nil {
				return err
			}
		}

		// 若指定自动激活，切入生效池；破坏性变更仅作非阻断审计留痕
		if in.AutoActivate {
			// 停用同产品同名旧版本
			_ = tx.Model(&models.ProtoSchema{}).Where("product_id = ? AND name = ? AND id != ?", in.ProductID, name, schema.ID).
				Updates(map[string]interface{}{"is_active": false}).Error
			_ = tx.Model(&models.ProtoOperation{}).
				Where("schema_id IN (SELECT id FROM contract_proto_schemas WHERE product_id = ? AND name = ? AND id != ?)", in.ProductID, name, schema.ID).
				Updates(map[string]interface{}{"is_active": false}).Error

			if err := tx.Model(&models.ProtoSchema{}).Where("id = ?", schema.ID).
				Updates(map[string]interface{}{"is_active": true}).Error; err != nil {
				return err
			}
			if err := tx.Model(&models.ProtoOperation{}).Where("schema_id = ?", schema.ID).
				Updates(map[string]interface{}{"is_active": true}).Error; err != nil {
				return err
			}

			schema.IsActive = true
			for i := range insertedOps {
				insertedOps[i].IsActive = true
			}

			if prep.hasActivePrev && len(prep.breakingRules) > 0 {
				affected := FindAffectedDependentsForProduct(tx, in.ProductID, prep.breakingRules, r.compiledFilesForProduct(in.ProductID))
				auditSource := models.BreakingSourceAutoActivate
				var pubRunID *uint64
				var triggeredBy string
				var metaPtr *BreakingBundleMeta
				if in.BreakingAudit != nil {
					if strings.TrimSpace(in.BreakingAudit.Source) != "" {
						auditSource = in.BreakingAudit.Source
					}
					pubRunID = in.BreakingAudit.PublishRunID
					triggeredBy = in.BreakingAudit.TriggeredBy
					if in.BreakingAudit.BundleBySchema != nil {
						if m, ok := in.BreakingAudit.BundleBySchema[schema.ID]; ok {
							mCopy := m
							metaPtr = &mCopy
						}
					}
				}
				activePrev := prep.activePrev
				obs, obsErr := persistBreakingChangeObservation(
					tx, auditSource, pubRunID, triggeredBy, metaPtr,
					&activePrev, &schema, prep.breakingRules, affected,
				)
				if obsErr != nil {
					return obsErr
				}
				observedBreaking = obs
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, 0, err
	}

	if in.AutoActivate {
		_ = r.ReloadProduct(in.ProductID)
		if observedBreaking != nil {
			if in.BreakingAudit != nil && in.BreakingAudit.OnObserved != nil {
				in.BreakingAudit.OnObserved(*observedBreaking)
			}
			r.notifyBreakingObserved(*observedBreaking)
		}
	}

	return &schema, insertedOps, inheritedOpCount, nil
}

// BatchActivateOptions 批量或单描述集激活控制参数
type BatchActivateOptions struct {
	AllowBreaking   bool
	BreakingReason  string
	SkipReload      bool
	AllowLargeBatch bool
	BreakingAudit   *BreakingAuditContext
}

// ActivateSchemaVersion 切换单个描述集为生效态
func (r *Registry) ActivateSchemaVersion(schemaID uint64, opts ...BatchActivateOptions) (*models.ProtoSchema, *models.ProtoSchema, int, error) {
	var opt BatchActivateOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.BreakingAudit == nil {
		opt.BreakingAudit = &BreakingAuditContext{Source: models.BreakingSourceManualActivate}
	} else if strings.TrimSpace(opt.BreakingAudit.Source) == "" {
		auditCopy := *opt.BreakingAudit
		auditCopy.Source = models.BreakingSourceManualActivate
		opt.BreakingAudit = &auditCopy
	}
	schemas, count, err := r.BatchActivate([]uint64{schemaID}, opt)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(schemas) == 0 {
		return nil, nil, 0, ErrSchemaNotFound
	}
	return nil, &schemas[0], count, nil
}

// BatchActivate 批量原子激活多个描述集 (单个数据库事务咨询锁 + CompileTrialPool 预编译仲裁；破坏性变更非阻断审计留痕)
func (r *Registry) BatchActivate(schemaIDs []uint64, opts ...BatchActivateOptions) ([]models.ProtoSchema, int, error) {
	if len(schemaIDs) == 0 {
		return nil, 0, errors.New("待激活描述集列表不能为空")
	}

	var skipReload bool
	var allowLargeBatch bool
	var auditCtx *BreakingAuditContext
	if len(opts) > 0 {
		skipReload = opts[0].SkipReload
		allowLargeBatch = opts[0].AllowLargeBatch
		auditCtx = opts[0].BreakingAudit
	}
	if !allowLargeBatch && len(schemaIDs) > 100 {
		return nil, 0, errors.New("单次批量激活不能超过 100 个描述集")
	}

	expectedProductID, err := lookupSchemaProductID(r.db, schemaIDs[0])
	if err != nil {
		return nil, 0, err
	}

	var activatedSchemas []models.ProtoSchema
	var totalActiveOps int
	var observations []SchemaBreakingObservation
	var batchProductID uint

	err = r.db.Transaction(func(tx *gorm.DB) error {
		// 按 product_id 分片的咨询锁防并发竞争
		if err := productRegistryLock(tx, expectedProductID); err != nil {
			return err
		}

		var targets []models.ProtoSchema
		if err := tx.Where("id IN ?", schemaIDs).Find(&targets).Error; err != nil {
			return err
		}
		if len(targets) != len(schemaIDs) {
			return ErrSchemaNotFound
		}

		batchProductID = targets[0].ProductID
		if batchProductID != expectedProductID {
			return errors.New("描述集所属产品域发生并发变更，请重试")
		}
		for _, t := range targets {
			if t.ProductID != batchProductID {
				return errors.New("同一批次激活请求中的描述集必须属于同一产品域")
			}
			if !models.IsAllowedGitProtoSource(t.SourceType) {
				return fmt.Errorf("%w: 描述集 [%s v%d] 来源为 %s", ErrSchemaSourceArchived, t.Name, t.Version, t.SourceType)
			}
		}

		// 检查同批次是否包含同名多版本
		targetNamesMap := make(map[string]uint64)
		for _, t := range targets {
			if existingID, exists := targetNamesMap[t.Name]; exists && existingID != t.ID {
				return errors.New("同一批次激活请求中不能包含同名描述集的不同版本")
			}
			targetNamesMap[t.Name] = t.ID
		}

		// 静默采集候选版本与同名当前生效版本的 AST 破坏性变更（仅用于审计留痕，不再阻断激活）
		type pendingBreakingObs struct {
			active     models.ProtoSchema
			target     models.ProtoSchema
			violations []BreakingRuleViolation
		}
		var pendingObs []pendingBreakingObs
		for _, t := range targets {
			var active models.ProtoSchema
			if err := tx.Where("product_id = ? AND name = ? AND is_active = true AND id != ?", batchProductID, t.Name, t.ID).First(&active).Error; err == nil {
				activeOwn, err := ExtractOwnFilesFromSchema(&active)
				if err == nil {
					targetOwn, err := ExtractOwnFilesFromSchema(&t)
					if err == nil {
						v := DetectBreakingChanges(activeOwn, targetOwn)
						if len(v) > 0 {
							pendingObs = append(pendingObs, pendingBreakingObs{
								active:     active,
								target:     t,
								violations: v,
							})
						}
					}
				}
			}
		}

		// 构造 S_next = 当前产品生效池中不包含 targets 同名项目的 Schema ∪ targets
		var currentActive []models.ProtoSchema
		_ = tx.Where("product_id = ? AND is_active = true", batchProductID).Find(&currentActive).Error

		sNextMap := make(map[string]models.ProtoSchema)
		for _, ca := range currentActive {
			if _, replaced := targetNamesMap[ca.Name]; !replaced {
				sNextMap[ca.Name] = ca
			}
		}
		targetIDSet := make(map[uint64]bool, len(targets))
		for _, t := range targets {
			targetIDSet[t.ID] = true
			t.IsActive = true
			sNextMap[t.Name] = t
		}

		// 确定性排序 sNext：已有生效契约在前、待激活候选契约在后，同组按 ID 升序，消除 Go map 随机遍历导致的冲突归属抖动
		sNext := make([]models.ProtoSchema, 0, len(sNextMap))
		for _, s := range sNextMap {
			sNext = append(sNext, s)
		}
		sort.Slice(sNext, func(i, j int) bool {
			iTarget := targetIDSet[sNext[i].ID]
			jTarget := targetIDSet[sNext[j].ID]
			if iTarget != jTarget {
				return !iTarget
			}
			return sNext[i].ID < sNext[j].ID
		})

		sNextOps := preloadSchemaOpsMap(tx, sNext)

		// 执行试编译演练门禁
		if err := r.CompileTrialPool(sNext, sNextOps); err != nil {
			return err
		}

		// 停用同产品所有被替换的同名旧版本
		targetNames := make([]string, 0, len(targetNamesMap))
		for name := range targetNamesMap {
			targetNames = append(targetNames, name)
		}

		_ = tx.Model(&models.ProtoSchema{}).
			Where("product_id = ? AND name IN ? AND id NOT IN ?", batchProductID, targetNames, schemaIDs).
			Updates(map[string]interface{}{"is_active": false}).Error
		_ = tx.Model(&models.ProtoOperation{}).
			Where("schema_id IN (SELECT id FROM contract_proto_schemas WHERE product_id = ? AND name IN ? AND id NOT IN ?)", batchProductID, targetNames, schemaIDs).
			Updates(map[string]interface{}{"is_active": false}).Error

		// 激活 targets
		if err := tx.Model(&models.ProtoSchema{}).Where("id IN ?", schemaIDs).
			Updates(map[string]interface{}{"is_active": true}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.ProtoOperation{}).Where("schema_id IN ?", schemaIDs).
			Updates(map[string]interface{}{"is_active": true}).Error; err != nil {
			return err
		}

		// 激活成功后落库破坏性变更审计事件
		if len(pendingObs) > 0 {
			auditSource := models.BreakingSourceBatchActivate
			var pubRunID *uint64
			var triggeredBy string
			if auditCtx != nil {
				if strings.TrimSpace(auditCtx.Source) != "" {
					auditSource = auditCtx.Source
				}
				pubRunID = auditCtx.PublishRunID
				triggeredBy = auditCtx.TriggeredBy
			}
			for i := range pendingObs {
				p := &pendingObs[i]
				affected := FindAffectedDependentsForProduct(tx, batchProductID, p.violations, r.compiledFilesForProduct(batchProductID))
				var metaPtr *BreakingBundleMeta
				if auditCtx != nil && auditCtx.BundleBySchema != nil {
					if m, ok := auditCtx.BundleBySchema[p.target.ID]; ok {
						mCopy := m
						metaPtr = &mCopy
					}
				}
				obs, obsErr := persistBreakingChangeObservation(
					tx, auditSource, pubRunID, triggeredBy, metaPtr,
					&p.active, &p.target, p.violations, affected,
				)
				if obsErr != nil {
					return obsErr
				}
				if obs != nil {
					observations = append(observations, *obs)
				}
			}
		}

		activatedSchemas = targets
		for i := range activatedSchemas {
			activatedSchemas[i].IsActive = true
		}

		for _, s := range sNext {
			totalActiveOps += len(sNextOps[s.ID])
		}

		return nil
	})
	if err != nil {
		return nil, 0, err
	}

	if !skipReload {
		_ = r.ReloadProduct(batchProductID)
	}
	for _, obs := range observations {
		if auditCtx != nil && auditCtx.OnObserved != nil {
			auditCtx.OnObserved(obs)
		}
		r.notifyBreakingObserved(obs)
	}
	return activatedSchemas, totalActiveOps, nil
}

// DeactivateSchemaVersion 停用指定已生效描述集 (带反向依赖 CompileTrialPool 保护)
func (r *Registry) DeactivateSchemaVersion(schemaID uint64) (*models.ProtoSchema, int, error) {
	expectedProductID, err := lookupSchemaProductID(r.db, schemaID)
	if err != nil {
		return nil, 0, err
	}

	var target models.ProtoSchema
	var deactivatedOps int

	err = r.db.Transaction(func(tx *gorm.DB) error {
		// 按 product_id 分片的咨询锁防并发竞争
		if err := productRegistryLock(tx, expectedProductID); err != nil {
			return err
		}

		if err := tx.First(&target, schemaID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSchemaNotFound
			}
			return err
		}
		if target.ProductID != expectedProductID {
			return errors.New("描述集所属产品域发生并发变更，请重试")
		}
		if !target.IsActive {
			return errors.New("该描述集版本本来未生效")
		}

		// 构造 S_next = 当前产品所有生效 Schema 剔除 target
		var currentActive []models.ProtoSchema
		_ = tx.Where("product_id = ? AND is_active = true AND id != ?", target.ProductID, schemaID).Find(&currentActive).Error

		sNextOps := preloadSchemaOpsMap(tx, currentActive)

		// 对 S_next 进行预编译校验反向依赖
		if err := r.CompileTrialPool(currentActive, sNextOps); err != nil {
			return err
		}

		if err := tx.Model(&models.ProtoSchema{}).Where("id = ?", schemaID).
			Updates(map[string]interface{}{"is_active": false}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.ProtoOperation{}).Where("schema_id = ?", schemaID).
			Updates(map[string]interface{}{"is_active": false}).Error; err != nil {
			return err
		}

		var count int64
		_ = tx.Model(&models.ProtoOperation{}).Where("schema_id = ?", schemaID).Count(&count).Error
		deactivatedOps = int(count)

		target.IsActive = false
		return nil
	})
	if err != nil {
		return nil, 0, err
	}

	_ = r.ReloadProduct(target.ProductID)
	return &target, deactivatedOps, nil
}

// DeleteSchemaVersion 删除未生效的描述集版本
func (r *Registry) DeleteSchemaVersion(schemaID uint64) (*models.ProtoSchema, error) {
	expectedProductID, err := lookupSchemaProductID(r.db, schemaID)
	if err != nil {
		return nil, err
	}

	var schema models.ProtoSchema
	err = r.db.Transaction(func(tx *gorm.DB) error {
		if err := productRegistryLock(tx, expectedProductID); err != nil {
			return err
		}

		if err := tx.First(&schema, schemaID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSchemaNotFound
			}
			return err
		}
		if schema.ProductID != expectedProductID {
			return errors.New("描述集所属产品域发生并发变更，请重试")
		}

		if schema.IsActive {
			return ErrDeleteActiveSchema
		}

		if err := tx.Where("schema_id = ?", schemaID).Delete(&models.ProtoOperation{}).Error; err != nil {
			return err
		}
		return tx.Delete(&schema).Error
	})
	if err != nil {
		return nil, err
	}

	return &schema, nil
}

// DetectBreakingChangesAgainstActive 对比指定描述集名称的当前生效版本与候选描述集二进制（默认 product_id=0）
func (r *Registry) DetectBreakingChangesAgainstActive(name string, candidateBytes []byte) ([]BreakingRuleViolation, error) {
	return r.DetectBreakingChangesAgainstActiveForProduct(0, name, candidateBytes)
}

// DetectBreakingChangesAgainstActiveForProduct 按 product_id 隔离对比当前生效版本与候选描述集二进制
func (r *Registry) DetectBreakingChangesAgainstActiveForProduct(productID uint, name string, candidateBytes []byte) ([]BreakingRuleViolation, error) {
	var active models.ProtoSchema
	err := r.db.Where("product_id = ? AND name = ? AND is_active = true", productID, name).First(&active).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	activeOwn, err := ExtractOwnFilesFromSchema(&active)
	if err != nil {
		return nil, err
	}
	candidateSchema := &models.ProtoSchema{
		Name:            name,
		DescriptorBytes: candidateBytes,
	}
	candidateOwn, err := ExtractOwnFilesFromSchema(candidateSchema)
	if err != nil {
		return nil, err
	}
	return DetectBreakingChanges(activeOwn, candidateOwn), nil
}

func stripDecoderPIDSuffix(serviceName string) string {
	return agentproto.StripRuntimePIDSuffix(serviceName)
}

// LookupOperation 检索已编译生效的接口元数据（默认 product_id=0）
func (r *Registry) LookupOperation(serviceName, operation string) *CompiledOperation {
	return r.LookupOperationForProduct(0, serviceName, operation)
}

// LookupOperationForProduct 按 product_id 检索指定产品池中已编译生效的接口元数据
func (r *Registry) LookupOperationForProduct(productID uint, serviceName, operation string) *CompiledOperation {
	compiled := r.CurrentForProduct(productID)
	if compiled == nil {
		return nil
	}

	cloneWithIgnorePaths := func(op *CompiledOperation, ignoreKeys ...string) *CompiledOperation {
		cloned := *op
		cloned.ServiceName = serviceName
		for _, k := range ignoreKeys {
			if k == "" {
				continue
			}
			if paths, ok := compiled.ServiceIgnores[k]; ok && len(paths) > 0 {
				cloned.ServiceIgnorePaths = paths
				return &cloned
			}
		}
		return &cloned
	}

	lookupByName := func(candidate string) *CompiledOperation {
		if op, ok := compiled.Operations[candidate+":"+operation]; ok {
			return cloneWithIgnorePaths(op, serviceName, candidate, op.ServiceName)
		}
		if aliasTarget, ok := compiled.ServiceAliases[candidate]; ok {
			if op, ok2 := compiled.Operations[aliasTarget+":"+operation]; ok2 {
				return cloneWithIgnorePaths(op, serviceName, candidate, aliasTarget, op.ServiceName)
			}
		}
		return nil
	}

	// 1 & 2. 精确直查与 DB 显式 ServiceAliases 映射
	if op := lookupByName(serviceName); op != nil {
		return op
	}
	// 3. PID 后缀归一化重试
	if norm := stripDecoderPIDSuffix(serviceName); norm != "" && norm != serviceName {
		if op := lookupByName(norm); op != nil {
			return op
		}
	}

	// 4. 结构化前缀零配置回退（支持带 package 全限定与非歧义短名双分支 + 四级 ServiceIgnorePaths 继承）
	parsed := agentproto.ParseRuntimeServiceName(serviceName)
	if parsed.BaseServiceName == "" {
		return nil
	}
	if parsed.IsFullProtoFormat {
		if op, ok := compiled.Operations[parsed.BaseServiceName+":"+operation]; ok {
			return cloneWithIgnorePaths(op, serviceName, parsed.Normalized, parsed.BaseServiceName, op.ServiceName)
		}
		if aliasTarget, ok := compiled.ServiceAliases[parsed.BaseServiceName]; ok {
			if op, ok2 := compiled.Operations[aliasTarget+":"+operation]; ok2 {
				return cloneWithIgnorePaths(op, serviceName, parsed.Normalized, parsed.BaseServiceName, aliasTarget, op.ServiceName)
			}
		}
		return nil
	}

	shortKey := parsed.BaseServiceName + ":" + operation
	if !compiled.AmbiguousShortOps[shortKey] {
		if op, ok := compiled.ShortOperations[shortKey]; ok {
			return cloneWithIgnorePaths(op, serviceName, parsed.Normalized, parsed.BaseServiceName, op.ServiceName)
		}
	}
	return nil
}

// DecodePayloadToJSON 动态反序列化单条载荷并转换为规范 JSON（默认 product_id=0）
func (r *Registry) DecodePayloadToJSON(serviceName, operation string, msgType uint8, payload []byte) DecodeResult {
	return r.DecodePayloadToJSONForProduct(0, serviceName, operation, msgType, payload)
}

// DecodePayloadToJSONForProduct 按 product_id 隔离动态反序列化单条载荷并转换为规范 JSON
func (r *Registry) DecodePayloadToJSONForProduct(productID uint, serviceName, operation string, msgType uint8, payload []byte) DecodeResult {
	op := r.LookupOperationForProduct(productID, serviceName, operation)
	if op == nil {
		return DecodeResult{
			DecodeStatus: DecodeStatusNoSchemaRawHex,
			RawHex:       hex.EncodeToString(payload),
		}
	}

	var desc protoreflect.MessageDescriptor
	switch msgType {
	case crosrpc.MsgTypeReq:
		desc = op.ReqDesc
	case crosrpc.MsgTypeRsp, crosrpc.MsgTypeRspSeg:
		desc = op.RspDesc
	default:
		if op.ReqDesc != nil {
			desc = op.ReqDesc
		} else {
			desc = op.RspDesc
		}
	}

	if desc == nil {
		return DecodeResult{
			DecodeStatus:  DecodeStatusNoSchemaRawHex,
			SchemaID:      &op.SchemaID,
			SchemaVersion: &op.SchemaVersion,
			SchemaName:    op.SchemaName,
			RawHex:        hex.EncodeToString(payload),
		}
	}

	msg := dynamicpb.NewMessage(desc)
	if err := proto.Unmarshal(payload, msg); err != nil {
		return DecodeResult{
			DecodeStatus:    DecodeStatusDecodeErrRawHex,
			SchemaID:        &op.SchemaID,
			SchemaVersion:   &op.SchemaVersion,
			SchemaName:      op.SchemaName,
			MessageFullName: string(desc.FullName()),
			RawHex:          hex.EncodeToString(payload),
		}
	}

	opts := protojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: false,
	}
	jsonBytes, err := opts.Marshal(msg)
	if err != nil {
		return DecodeResult{
			DecodeStatus:    DecodeStatusDecodeErrRawHex,
			SchemaID:        &op.SchemaID,
			SchemaVersion:   &op.SchemaVersion,
			SchemaName:      op.SchemaName,
			MessageFullName: string(desc.FullName()),
			RawHex:          hex.EncodeToString(payload),
		}
	}

	return DecodeResult{
		DecodeStatus:    DecodeStatusDecodedJSON,
		SchemaID:        &op.SchemaID,
		SchemaVersion:   &op.SchemaVersion,
		SchemaName:      op.SchemaName,
		MessageFullName: string(desc.FullName()),
		JSONBytes:       jsonBytes,
	}
}

// DecodeCrosFrame 解析单帧 CROS RPC 字节流并动态解码 Payload（默认 product_id=0）
func (r *Registry) DecodeCrosFrame(rawFrame []byte, isTruncated bool) (*DecodedFrameResult, error) {
	return r.DecodeCrosFrameForProduct(0, rawFrame, isTruncated)
}

// DecodeCrosFrameForProduct 按 product_id 隔离解析单帧 CROS RPC 字节流并动态解码 Payload
func (r *Registry) DecodeCrosFrameForProduct(productID uint, rawFrame []byte, isTruncated bool) (*DecodedFrameResult, error) {
	parsed, err := crosrpc.ParsePacket(rawFrame)
	if err != nil {
		return nil, err
	}

	res := &DecodedFrameResult{
		CommHead:    parsed.Comm,
		ReqHead:     parsed.Req,
		RspHead:     parsed.Rsp,
		MngHead:     parsed.Mng,
		ExtendHeads: parsed.ExtendHeads,
	}

	if isTruncated || parsed.IsTruncated {
		res.Decode = DecodeResult{
			DecodeStatus: DecodeStatusTruncated,
			RawHex:       hex.EncodeToString(rawFrame),
		}
		return res, nil
	}

	if parsed.Mng != nil {
		res.Decode = DecodeResult{
			DecodeStatus: DecodeStatusMngRaw,
			RawHex:       hex.EncodeToString(rawFrame),
		}
		return res, nil
	}

	if parsed.Req != nil {
		res.ServiceName = parsed.Req.ServiceName
		res.Operation = parsed.Req.Operation
	} else if parsed.Rsp != nil {
		res.ServiceName = parsed.Rsp.ServiceName
		res.Operation = parsed.Rsp.Operation
	}

	if parsed.PayloadOffset < len(rawFrame) {
		payloadEnd := parsed.PayloadOffset + parsed.PayloadLen
		if payloadEnd > len(rawFrame) {
			payloadEnd = len(rawFrame)
		}
		res.Payload = rawFrame[parsed.PayloadOffset:payloadEnd]
	}

	res.Decode = r.DecodePayloadToJSONForProduct(productID, res.ServiceName, res.Operation, parsed.Comm.MsgType, res.Payload)
	return res, nil
}

// GetOperationSchemaTree 根据方法 ID 反射提取请求与应答字段字典树 (支持生效与未生效草稿包闭包解析)
func (r *Registry) GetOperationSchemaTree(opID uint64) (*OperationSchemaTreeDTO, error) {
	var op models.ProtoOperation
	if err := r.db.First(&op, opID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("方法不存在")
		}
		return nil, err
	}

	var schema models.ProtoSchema
	if err := r.db.First(&schema, op.SchemaID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSchemaNotFound
		}
		return nil, err
	}

	if len(schema.DescriptorBytes) == 0 {
		return nil, errors.New("描述集二进制为空")
	}

	var files *protoregistry.Files
	compiled := r.CurrentForProduct(schema.ProductID)

	// 若该描述集正处于生效态，优先按文件/Schema 闭包复用已编译注册表
	if schema.IsActive && compiled != nil {
		if op.ProtoFile != "" && compiled.FileClosures != nil {
			files = compiled.FileClosures[op.ProtoFile]
		}
		if files == nil && compiled.SchemaFiles != nil {
			files = compiled.SchemaFiles[schema.ID]
		}
		if files == nil {
			files = compiled.Files
		}
	}
	if files == nil {
		// 对未生效历史/草稿包或尚未命中闭包的生效包，按 op.ProtoFile 有向依赖闭包优先构建反射类型库
		filesMap := make(map[string]*descriptorpb.FileDescriptorProto)

		// 1. 载入当前产品所有生效包
		var activeSchemas []models.ProtoSchema
		_ = r.db.Where("product_id = ? AND is_active = true", schema.ProductID).Find(&activeSchemas).Error
		for _, s := range activeSchemas {
			if len(s.DescriptorBytes) > 0 {
				var fds descriptorpb.FileDescriptorSet
				if err := proto.Unmarshal(s.DescriptorBytes, &fds); err == nil {
					for _, f := range fds.File {
						filesMap[f.GetName()] = f
					}
				}
			}
		}

		// 2. 载入当前产品最新 BASE_LIB（即使未激活）
		var baseSchemas []models.ProtoSchema
		_ = r.db.Where("product_id = ? AND category = ?", schema.ProductID, models.ProtoCategoryBaseLib).Order("version DESC").Find(&baseSchemas).Error
		for _, bs := range baseSchemas {
			if len(bs.DescriptorBytes) > 0 {
				var fds descriptorpb.FileDescriptorSet
				if err := proto.Unmarshal(bs.DescriptorBytes, &fds); err == nil {
					for _, f := range fds.File {
						filesMap[f.GetName()] = f
					}
				}
			}
		}

		// 3. 载入目标 Schema 自有文件（覆盖同名）
		var targetFds descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(schema.DescriptorBytes, &targetFds); err != nil {
			return nil, fmt.Errorf("解析描述集失败: %w", err)
		}
		for _, f := range targetFds.File {
			filesMap[f.GetName()] = f
		}

		if op.ProtoFile != "" && filesMap[op.ProtoFile] != nil {
			if closureSorted, _, cErr := collectDirectedClosureProtos([]string{op.ProtoFile}, filesMap); cErr == nil && len(closureSorted) > 0 {
				if closureReg, rErr := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: closureSorted}); rErr == nil {
					files = closureReg
				}
			}
		}
		if files == nil {
			sortedFiles, _, err := topologicalSortFiles(filesMap)
			if err != nil {
				return nil, fmt.Errorf("临时构建依赖闭包拓扑排序失败: %w", err)
			}

			tempFiles, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sortedFiles})
			if err != nil {
				return nil, fmt.Errorf("构建反射类型库失败: %w", err)
			}
			files = tempFiles
		}
	}

	var opIgnores []string
	if len(op.DiffIgnorePaths) > 0 {
		_ = json.Unmarshal(op.DiffIgnorePaths, &opIgnores)
	}
	if opIgnores == nil {
		opIgnores = []string{}
	}

	var inheritedIgnores []string
	var svc models.ModuleService
	if err := r.db.Where("product_id = ? AND service_name = ?", op.ProductID, op.ServiceName).First(&svc).Error; err == nil {
		if len(svc.DiffIgnorePaths) > 0 {
			_ = json.Unmarshal(svc.DiffIgnorePaths, &inheritedIgnores)
		}
	}
	if inheritedIgnores == nil {
		inheritedIgnores = []string{}
	}

	allIgnores := append(append([]string{}, opIgnores...), inheritedIgnores...)

	dto := &OperationSchemaTreeDTO{
		OperationID:          fmt.Sprintf("%d", op.ID),
		OperationIDSnake:     fmt.Sprintf("%d", op.ID),
		ServiceName:          op.ServiceName,
		ServiceNameSnake:     op.ServiceName,
		Operation:            op.Operation,
		ProtoFile:            op.ProtoFile,
		ProtoFileSnake:       op.ProtoFile,
		ClientStreaming:      op.ClientStreaming,
		ServerStreaming:      op.ServerStreaming,
		DiffIgnorePaths:      opIgnores,
		DiffIgnoreSnake:      opIgnores,
		InheritedIgnorePaths: inheritedIgnores,
		InheritedIgnoreSnake: inheritedIgnores,
	}

	if op.ReqMessageFullName != "" {
		if d, err := files.FindDescriptorByName(protoreflect.FullName(op.ReqMessageFullName)); err == nil && d != nil {
			if md, ok := d.(protoreflect.MessageDescriptor); ok {
				fields := ExtractMessageFieldTreeWithIgnores(md, allIgnores)
				subTree := &MessageSubTreeDTO{
					FullName: op.ReqMessageFullName,
					Fields:   fields,
				}
				dto.ReqMessage = subTree
				dto.ReqMessageSnake = subTree
			}
		}
	}

	if op.RspMessageFullName != "" {
		if d, err := files.FindDescriptorByName(protoreflect.FullName(op.RspMessageFullName)); err == nil && d != nil {
			if md, ok := d.(protoreflect.MessageDescriptor); ok {
				fields := ExtractMessageFieldTreeWithIgnores(md, allIgnores)
				subTree := &MessageSubTreeDTO{
					FullName: op.RspMessageFullName,
					Fields:   fields,
				}
				dto.RspMessage = subTree
				dto.RspMessageSnake = subTree
			}
		}
	}

	return dto, nil
}

// UpdateOperationIgnorePaths 更新单接口方法级专属回归对比忽略字段清单
func (r *Registry) UpdateOperationIgnorePaths(opID uint64, paths []string) (*models.ProtoOperation, *models.ProtoOperation, error) {
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return nil, nil, errors.New("忽略路径不能包含空字符串")
		}
		if strings.ContainsAny(trimmed, "\n\r\t\x00") {
			return nil, nil, errors.New("忽略路径包含非法控制字符")
		}
	}

	var op models.ProtoOperation
	if err := r.db.First(&op, opID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errors.New("方法不存在")
		}
		return nil, nil, err
	}

	beforeOp := op

	pathsJSON, err := json.Marshal(paths)
	if err != nil {
		return nil, nil, fmt.Errorf("序列化忽略路径失败: %w", err)
	}

	if err := r.db.Model(&models.ProtoOperation{}).Where("id = ?", opID).
		Update("diff_ignore_paths", datatypes.JSON(pathsJSON)).Error; err != nil {
		return nil, nil, err
	}

	op.DiffIgnorePaths = datatypes.JSON(pathsJSON)
	_ = r.ReloadProduct(op.ProductID)

	return &beforeOp, &op, nil
}

// LoadVersion 不加载其他产品或默认池，返回本次任务独占的只读视图。
func LoadVersion(db *gorm.DB, pid, vid uint) (*Registry, error) {
	return (&Registry{db: db}).ForVersion(pid, vid)
}
func (r *Registry) Snapshot(pid uint) models.ContractSnapshot {
	if compiled := r.CurrentForProduct(pid); compiled != nil {
		return models.ContractSnapshot{VersionID: compiled.VersionID, Fingerprint: compiled.Fingerprint}
	}
	return models.ContractSnapshot{}
}

// FrozenVersion 仅标识已脱离数据库的任务快照，避免评估中重新解析默认版本。
func (r *Registry) FrozenVersion(pid uint) models.ContractSnapshot {
	if r == nil || r.db != nil {
		return models.ContractSnapshot{}
	}
	return r.Snapshot(pid)
}
