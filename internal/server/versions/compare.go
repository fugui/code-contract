package versions

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

type ContractChange struct {
	Service          string `json:"service_name"`
	Operation        string `json:"operation,omitempty"`
	Change           string `json:"change"`
	RequestChanged   bool   `json:"request_changed,omitempty"`
	ResponseChanged  bool   `json:"response_changed,omitempty"`
	StreamingChanged bool   `json:"streaming_changed,omitempty"`
}
type Comparison struct {
	Left     models.ContractSnapshot `json:"left"`
	Right    models.ContractSnapshot `json:"right"`
	Services []ContractChange        `json:"services"`
	Methods  []ContractChange        `json:"methods"`
}

// 对消息可达的字段和枚举计算签名。按全名记录已访问类型，处理递归引用。
// 不比较文件路径、注释、字段声明顺序和没有被方法引用的嵌套类型。
func messageSignature(root protoreflect.MessageDescriptor) ([32]byte, error) {
	types := map[protoreflect.FullName]any{}
	var visit func(protoreflect.MessageDescriptor)
	visit = func(m protoreflect.MessageDescriptor) {
		if types[m.FullName()] != nil {
			return
		}
		d := protodesc.ToDescriptorProto(m)
		d.NestedType = nil
		d.EnumType = nil
		sort.Slice(d.Field, func(i, j int) bool { return d.Field[i].GetNumber() < d.Field[j].GetNumber() })
		types[m.FullName()] = struct {
			Syntax  string
			Message *descriptorpb.DescriptorProto
		}{m.Syntax().String(), d}
		for i := 0; i < m.Fields().Len(); i++ {
			f := m.Fields().Get(i)
			if child := f.Message(); child != nil {
				visit(child)
			}
			if enum := f.Enum(); enum != nil {
				types[enum.FullName()] = protodesc.ToEnumDescriptorProto(enum)
			}
		}
	}
	visit(root)
	raw, err := json.Marshal([]any{root.FullName(), types})
	return sha256.Sum256(raw), err
}

type signature struct {
	request, response          [32]byte
	clientStream, serverStream bool
}
type serviceMethods map[string]map[string]signature

func signatures(pool *decoder.CompiledRegistry) (serviceMethods, error) {
	services := serviceMethods{}
	cache := map[protoreflect.MessageDescriptor][32]byte{}
	for _, op := range pool.Operations {
		for _, d := range []protoreflect.MessageDescriptor{op.ReqDesc, op.RspDesc} {
			if d == nil {
				return nil, fmt.Errorf("%w: %s.%s 缺少消息描述", models.ErrVersionConflict, op.ServiceName, op.Operation)
			}
			if _, ok := cache[d]; !ok {
				h, err := messageSignature(d)
				if err != nil {
					return nil, err
				}
				cache[d] = h
			}
		}
		if services[op.ServiceName] == nil {
			services[op.ServiceName] = map[string]signature{}
		}
		services[op.ServiceName][op.Operation] = signature{cache[op.ReqDesc], cache[op.RspDesc], op.ClientStreaming, op.ServerStreaming}
	}
	return services, nil
}

func sortedUnion[V any](a, b map[string]V) []string {
	out := make([]string, 0, len(a)+len(b))
	for name := range a {
		out = append(out, name)
	}
	for name := range b {
		if _, ok := a[name]; !ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
func changeKind(left, right bool) string {
	if !left {
		return "ADDED"
	}
	if !right {
		return "REMOVED"
	}
	return "MODIFIED"
}

func Compare(db *gorm.DB, pid, left, right uint) (*Comparison, error) {
	if left == 0 || right == 0 || left == right {
		return nil, models.ErrInvalidVersion
	}
	var rows []models.ProductVersion
	if err := db.Select("id,active_fingerprint,published_at").Where("product_id=? AND id IN ?", pid, []uint{left, right}).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) != 2 {
		return nil, gorm.ErrRecordNotFound
	}
	for _, v := range rows {
		if v.PublishedAt == nil || v.ActiveFingerprint == "" {
			return nil, fmt.Errorf("%w: 版本 #%d 尚未发布", models.ErrVersionConflict, v.ID)
		}
	}
	load := func(id uint) (models.ContractSnapshot, serviceMethods, error) {
		reg, err := decoder.LoadVersion(db, pid, id)
		if err != nil {
			return models.ContractSnapshot{}, nil, err
		}
		services, err := signatures(reg.CurrentForProduct(pid))
		return reg.Snapshot(pid), services, err
	}
	l, a, err := load(left)
	if err != nil {
		return nil, err
	}
	r, b, err := load(right)
	if err != nil {
		return nil, err
	}
	// 两次加载各自处在独立的池事务。再次用同一条查询确认两侧仍同时生效。
	var n int64
	if err := db.Model(&models.ProductVersion{}).Where("product_id=? AND ((id=? AND active_fingerprint=?) OR (id=? AND active_fingerprint=?))", pid, left, l.Fingerprint, right, r.Fingerprint).Count(&n).Error; err != nil {
		return nil, err
	}
	if n != 2 {
		return nil, fmt.Errorf("%w: 比较期间发生发布，请重试", models.ErrVersionConflict)
	}
	out := &Comparison{Left: l, Right: r, Services: []ContractChange{}, Methods: []ContractChange{}}
	for _, svc := range sortedUnion(a, b) {
		before := len(out.Methods)
		for _, name := range sortedUnion(a[svc], b[svc]) {
			x, hasX := a[svc][name]
			y, hasY := b[svc][name]
			if hasX && hasY && x == y {
				continue
			}
			c := ContractChange{Service: svc, Operation: name, Change: changeKind(hasX, hasY)}
			if hasX && hasY {
				c.RequestChanged = x.request != y.request
				c.ResponseChanged = x.response != y.response
				c.StreamingChanged = x.clientStream != y.clientStream || x.serverStream != y.serverStream
			}
			out.Methods = append(out.Methods, c)
		}
		if before != len(out.Methods) {
			out.Services = append(out.Services, ContractChange{Service: svc, Change: changeKind(a[svc] != nil, b[svc] != nil)})
		}
	}
	return out, nil
}
