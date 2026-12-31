#!/usr/bin/env bash
set -euo pipefail

# TLA+ 模型检测入口脚本（独立于生产构建，零 CGO / 零 Go 依赖侵入）
# 默认模式：运行目标加固协议规约 (agent_lease_target.cfg)，预期退出码 0
# --audit 模式：运行当前代码现状规约 (agent_lease_current.cfg)，用于复现真实并发反例

TLA_VERSION="v1.8.0"
TLA_DOWNLOAD_URL="https://github.com/tlaplus/tlaplus/releases/download/${TLA_VERSION}/tla2tools.jar"
TLA_EXPECTED_SHA256="649f217632db06cd5ae2f6e4fc82a0ea0872e6471f7b6b59fe19a3e02db5abdf"
TLA_TOOLS_JAR="${TLA_TOOLS_JAR:-$HOME/.cache/tla/tla2tools.jar}"

SPEC_FILE="specs/tla/agent_lease.tla"
CFG_FILE="specs/tla/agent_lease_target.cfg"
MODE="target"

if [[ "${1:-}" == "--audit" ]]; then
  CFG_FILE="specs/tla/agent_lease_current.cfg"
  MODE="audit"
elif [[ -n "${1:-}" ]]; then
  echo "用法: $0 [--audit]" >&2
  exit 2
fi

if ! command -v java >/dev/null 2>&1; then
  echo "[verify-tla] 缺少 java（需要 JRE 11+，推荐安装 openjdk-21-jre-headless）" >&2
  exit 1
fi

if [[ ! -f "$TLA_TOOLS_JAR" ]]; then
  echo "[verify-tla] 未找到 ${TLA_TOOLS_JAR}，尝试从 ${TLA_DOWNLOAD_URL} 下载 (${TLA_VERSION})..."
  mkdir -p "$(dirname "$TLA_TOOLS_JAR")"
  if ! curl -fsSL -o "${TLA_TOOLS_JAR}.tmp" "$TLA_DOWNLOAD_URL"; then
    rm -f "${TLA_TOOLS_JAR}.tmp"
    echo "[verify-tla] 下载失败。内网环境请预置 tla2tools.jar 并通过 TLA_TOOLS_JAR=/path/to/tla2tools.jar 指定。" >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    actual_sha="$(sha256sum "${TLA_TOOLS_JAR}.tmp" | awk '{print $1}')"
    if [[ "$actual_sha" != "$TLA_EXPECTED_SHA256" ]]; then
      rm -f "${TLA_TOOLS_JAR}.tmp"
      echo "[verify-tla] SHA256 校验失败: expected=${TLA_EXPECTED_SHA256} actual=${actual_sha}" >&2
      exit 1
    fi
  fi
  mv "${TLA_TOOLS_JAR}.tmp" "$TLA_TOOLS_JAR"
fi

if [[ ! -f "$SPEC_FILE" || ! -f "$CFG_FILE" ]]; then
  echo "[verify-tla] 规约或配置缺失: spec=${SPEC_FILE} cfg=${CFG_FILE}" >&2
  exit 1
fi

METADIR="$(mktemp -d -t tlc-metadir.XXXXXX)"
trap 'rm -rf "$METADIR"' EXIT

if [[ "$MODE" == "audit" ]]; then
  echo "[verify-tla] AUDIT 模式：验证当前 lease.go/recovery.go/orchestrator.go 实现映射配置 (${CFG_FILE})"
else
  echo "[verify-tla] TARGET 模式：检测目标加固协议 (${CFG_FILE})"
fi

java -XX:+UseParallelGC -cp "$TLA_TOOLS_JAR" tlc2.TLC \
  -workers auto \
  -cleanup \
  -noGenerateSpecTE \
  -metadir "$METADIR" \
  -config "$CFG_FILE" \
  "$SPEC_FILE"
