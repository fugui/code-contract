#!/usr/bin/env node
/**
 * ADR-33 业务术语静态门禁 (TerminologyGuard)
 * L1 及以上（handlers/, models/, internal/server/, frontend/src/）禁用旧 "流量" / "事务(非DB)" 术语。
 */

import fs from 'node:fs';
import path from 'node:path';

const rootDir = process.cwd();

const SCAN_ROOTS = [
  'handlers',
  'models',
  'internal/server',
  'frontend/src',
];

const IGNORE_DIRS = new Set(['node_modules', 'dist', '.git', 'coverage']);
const CHECK_EXTS = new Set(['.go', '.ts', '.tsx']);

const BANNED_IDENTIFIERS = [
  /\bTrafficRecord\b/,
  /\bTrafficRecordSummary\b/,
  /\bTrafficDirIngress\b/,
  /\bTrafficDirEgress\b/,
  /\bEventTrafficFrame\b/,
  /\bcontract_traffic_records\b/,
  /\/api\/traffic-records\b/,
  /\bTRAFFIC_OBSERVED\b/,
  /\btraffic_retention_days\b/,
];

const BANNED_PHRASES = [
  '流量记录',
  '流量录制',
  '流量采集',
  '流量重放',
  '流量调试',
  '事务分析',
  '事务调用树',
  '事务闭包',
  '旁路通知',
  '消息队列',
];

function walkFiles(dir, out = []) {
  if (!fs.existsSync(dir)) return out;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (IGNORE_DIRS.has(entry.name)) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walkFiles(full, out);
    } else if (CHECK_EXTS.has(path.extname(entry.name))) {
      if (/_test\.go$/.test(entry.name) || /\.(test|spec)\.(ts|tsx|js|jsx)$/.test(entry.name)) {
        continue;
      }
      out.push(full);
    }
  }
  return out;
}

const violations = [];
for (const relRoot of SCAN_ROOTS) {
  const absRoot = path.join(rootDir, relRoot);
  for (const file of walkFiles(absRoot)) {
    const content = fs.readFileSync(file, 'utf8');
    const lines = content.split(/\r?\n/);
    lines.forEach((line, idx) => {
      for (const re of BANNED_IDENTIFIERS) {
        if (re.test(line)) {
          violations.push(`${path.relative(rootDir, file)}:${idx + 1}: banned ADR-33 identifier ${re}`);
        }
      }
      for (const phrase of BANNED_PHRASES) {
        if (line.includes(phrase)) {
          violations.push(`${path.relative(rootDir, file)}:${idx + 1}: banned ADR-33 phrase "${phrase}"`);
        }
      }
    });
  }
}

if (violations.length > 0) {
  console.error('TerminologyGuard violations found:');
  for (const v of violations) {
    console.error('  ' + v);
  }
  process.exit(1);
}

console.log('TerminologyGuard OK (0 ADR-33 violations across L1+ source files)');
