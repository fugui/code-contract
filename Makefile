BINARY          := code-contract-server
AGENT_BINARY    := code-contract-agent
FRONTEND_DIR    := frontend
DIST_DIR        := $(FRONTEND_DIR)/dist
NODE_MODULES    := $(FRONTEND_DIR)/node_modules

DEFAULT_VERSION := v0.7.0
include ../code-common/build-utils/version.mk
LDFLAGS         := $(VERSION_LDFLAGS)

COMMON_DIR      := ../code-common/frontend/src
COMMON_SRCS     := $(shell find $(COMMON_DIR) -type f 2>/dev/null)

# 自动收集前端与后端源码依赖
FRONTEND_SRCS   := $(shell find $(FRONTEND_DIR) -type f -not -path "*/node_modules/*" -not -path "*/dist/*" 2>/dev/null) $(COMMON_SRCS)
BACKEND_SRCS    := $(shell find . -type f \( -name "*.go" -o -name "go.mod" -o -name "go.sum" \) -not -path "*/$(FRONTEND_DIR)/*" -not -path "*/.git/*")

.PHONY: all build install frontend backend agent clean clean-bin run test test-unit test-db-gc lint lint-arch lint-docs verify-tla verify-tla-audit reset-db

# 默认运行目标
all: build

# 完整打包构建（前端 dist + 内嵌 Server 单二进制 + Agent 单二进制）
build: $(BINARY) $(AGENT_BINARY)

# 安装前端依赖
install: $(NODE_MODULES)

$(NODE_MODULES): $(FRONTEND_DIR)/package.json
	cd $(FRONTEND_DIR) && ( [ -d node_modules ] || npm install --no-package-lock )
	@touch $(NODE_MODULES)

# 编译构建前端静态资产 (frontend/dist/)
frontend: $(DIST_DIR)

$(DIST_DIR): $(NODE_MODULES) $(FRONTEND_SRCS)
	cd $(FRONTEND_DIR) && npm run build
	@touch $(DIST_DIR)

# 编译后端可执行文件
backend: $(BINARY)

$(BINARY): $(BACKEND_SRCS) $(DIST_DIR)
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/server

# 编译数据面 Agent 单二进制
agent: $(AGENT_BINARY)

$(AGENT_BINARY): $(BACKEND_SRCS)
	go build -ldflags "$(LDFLAGS)" -o $(AGENT_BINARY) ./cmd/agent

# 清理全部构建产物
clean:
	rm -rf $(DIST_DIR) $(BINARY) $(AGENT_BINARY) $(FRONTEND_DIR)/coverage coverage.out

# 仅清理 Go 二进制产物，保留 frontend/dist 供增量构建复用
clean-bin:
	rm -f $(BINARY) $(AGENT_BINARY)

# 仅运行纯单测（跳过需要 PostgreSQL 的隔离库测试）
test-unit:
	env TEST_DB_DSN= $(MAKE) test

# 清理因单测异常中断残留的孤儿临时测试库（code_test_*）
test-db-gc:
	@bash ../code-common/scripts/test-db-gc.sh

# 运行 Go 单元测试（支持在未构建 frontend/dist 前独立执行，自动过滤 node_modules 下的无关文件）
test:
	@clean_dist=0; \
	if [ ! -d "$(DIST_DIR)" ]; then \
		mkdir -p "$(DIST_DIR)" && touch "$(DIST_DIR)/.embed_placeholder"; \
		clean_dist=1; \
	fi; \
	cleanup() { if [ "$$clean_dist" = "1" ]; then rm -rf "$(DIST_DIR)"; fi; }; \
	trap cleanup EXIT; \
	pkgs=$$(go list ./... | grep -v '/$(FRONTEND_DIR)/'); \
	go fmt $$pkgs && go vet $$pkgs && go test -v $$pkgs
	cd $(FRONTEND_DIR) && npm test

# 快捷启动命令
run: build
	./$(BINARY)

# 执行前端静态代码检查与类型校验
lint: $(NODE_MODULES) lint-docs
	cd $(FRONTEND_DIR) && npm run lint
	node ../code-common/scripts/check-overlay-guard.mjs $(FRONTEND_DIR)/src
	node ../code-common/scripts/check-select-guard.mjs $(FRONTEND_DIR)/src
	$(MAKE) lint-arch

lint-docs:
	node scripts/check-docs.mjs

# 架构边界、模型前缀、RBAC 路由与 ADR-33 术语自动化门禁（零 DB 依赖）
lint-arch:
	go test ./cmd/agent -run TestAgentDependencies
	go test ./models -run 'TestArchitectureGuard|TestOwnModels_ExcludesSharedTables'
	go test ./handlers -run TestArchitectureGuard
	node scripts/check-terminology-guard.mjs
	node scripts/check-module-route-guard.mjs
	node scripts/check-file-size-guard.mjs

# 形式化验证：运行 TLA+ 模型检测（目标加固协议，需 JRE 11+ 与 tla2tools.jar）
verify-tla:
	@bash scripts/verify-tla.sh

# 形式化审计：按当前 lease.go/recovery.go 现状运行 TLA+ 暴露真实并发反例
verify-tla-audit:
	@bash scripts/verify-tla.sh --audit

# 清空本地 contract_* 业务数据并恢复内置检查规则与标准词库（保留 contract_settings 与平台共享表）
reset-db:
	go run ./cmd/resetdb
