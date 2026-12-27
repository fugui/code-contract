#!/usr/bin/env node
/**
 * 单文件行数软阈值告警门禁 (FileSizeGuard)
 * 防止后续迭代中再次出现超大单文件反弹。
 * 默认以软告警模式运行（退出码 0），仅在环境变量 FILE_SIZE_GUARD_STRICT=1 时阻断。
 */

import fs from 'node:fs';
import path from 'node:path';

const rootDir = process.cwd();

const SCAN_DIRS = [
  'handlers',
  'models',
  'pkg',
  path.join('internal', 'server'),
  path.join('frontend', 'src'),
];

const IGNORE_DIRS = new Set([
  'node_modules',
  'dist',
  '.git',
  'coverage',
  '__tests__',
  'vendor',
]);

const SOFT_THRESHOLDS = new Map([
  ['.go', 1000],
  ['.ts', 1000],
  ['.tsx', 1000],
  ['.css', 1500],
]);

function isExcludedFile(fileName) {
  return (
    fileName.endsWith('_test.go') ||
    fileName.endsWith('.pb.go') ||
    fileName.endsWith('.d.ts') ||
    /\.(test|spec)\.(ts|tsx|js|jsx)$/.test(fileName)
  );
}

function walkFiles(dir, out = []) {
  if (!fs.existsSync(dir)) return out;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (IGNORE_DIRS.has(entry.name)) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walkFiles(full, out);
    } else {
      const ext = path.extname(entry.name);
      if (!SOFT_THRESHOLDS.has(ext) || isExcludedFile(entry.name)) {
        continue;
      }
      out.push(full);
    }
  }
  return out;
}

function countLines(filePath) {
  const content = fs.readFileSync(filePath, 'utf8');
  if (content.length === 0) return 0;
  return content.split('\n').length;
}

const warnings = [];
let scannedCount = 0;

for (const relDir of SCAN_DIRS) {
  const files = walkFiles(path.join(rootDir, relDir));
  for (const file of files) {
    scannedCount++;
    const ext = path.extname(file);
    const threshold = SOFT_THRESHOLDS.get(ext);
    const lines = countLines(file);
    if (lines > threshold) {
      warnings.push({
        relPath: path.relative(rootDir, file),
        lines,
        threshold,
      });
    }
  }
}

warnings.sort((a, b) => b.lines - a.lines);

if (warnings.length === 0) {
  console.log(
    `✅ [FileSizeGuard] Scanned ${scannedCount} source files; all within soft thresholds (Go/TS/TSX <= 1000L, CSS <= 1500L).`
  );
  process.exit(0);
}

console.warn(
  `⚠️ [FileSizeGuard Soft Warning] ${warnings.length}/${scannedCount} source file(s) exceed soft thresholds (Go/TS/TSX > 1000L, CSS > 1500L):`
);
for (const item of warnings) {
  console.warn(`   - ${item.relPath}: ${item.lines} lines (soft limit ${item.threshold})`);
}
console.warn(
  '   Suggestion: consider extracting cohesive sub-modules, hooks, or stylesheets before adding more logic to these files.'
);

if (process.env.FILE_SIZE_GUARD_STRICT === '1') {
  console.error('❌ [FileSizeGuard] Failing because FILE_SIZE_GUARD_STRICT=1 is set.');
  process.exit(1);
}
process.exit(0);
