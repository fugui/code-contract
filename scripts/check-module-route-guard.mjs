#!/usr/bin/env node
/**
 * 微前端模块内路由前缀静态门禁 (ModuleRouteGuard)
 * 防止业务代码绕过 ModuleLink / useModuleNavigate / useModulePath，
 * 在嵌入宿主门户模式下丢失 /contract 路由前缀。
 */

import fs from 'node:fs';
import path from 'node:path';

const rootDir = process.cwd();
const srcRoot = path.join(rootDir, 'frontend', 'src');

const IGNORE_DIRS = new Set(['node_modules', 'dist', '.git', 'coverage', '__tests__']);
const CHECK_EXTS = new Set(['.ts', '.tsx']);

const ROUTER_IMPORT_WHITELIST = new Set([
  'App.tsx',
  path.join('routes', 'legacyRedirects.tsx'),
  path.join('hooks', 'useModulePath.ts'),
  path.join('components', 'ModuleLink.tsx'),
]);

const PORTAL_FLAG_WHITELIST = new Set(['App.tsx', 'vite-env.d.ts']);

const MODULE_ROUTE_SEGMENTS = [
  'dashboard',
  'record',
  'call-chains',
  'replay',
  'golden-suites',
  'discovery',
  'topology',
  'architecture',
  'proto-docs',
  'proto-catalog',
  'proto-sources',
  'proto-pipeline',
  'event-contracts',
  'proto-governance',
  'proto-remediation',
  'ci-gates',
  'schemas',
  'agents',
  'sessions',
  'admin/settings',
].join('|');

const DIRECT_ROUTER_IMPORT_RE =
  /import\s*\{([^}]+)\}\s*from\s*['"]react-router-dom['"]/;
const BANNED_ROUTER_SYMBOLS = ['Link', 'NavLink', 'Navigate', 'useNavigate'];

const RAW_HREF_MODULE_ROUTE_RE = new RegExp(
  `\\bhref\\s*=\\s*(?:\\{\\s*)?['"\`]\\/(?:${MODULE_ROUTE_SEGMENTS})(?:[/?#'"\`]|$)`,
  'g'
);

const RAW_WINDOW_NAV_MODULE_ROUTE_RE = new RegExp(
  `(?:window\\.location(?:\\.(?:href|assign|replace))?|window\\.open)\\s*(?:=|\\()\\s*['"\`]\\/(?:${MODULE_ROUTE_SEGMENTS})(?:[/?#'"\`]|$)`,
  'g'
);

const PORTAL_GLOBAL_RE = /\b__POWERED_BY_PORTAL__\b/;

function walkFiles(dir, out = []) {
  if (!fs.existsSync(dir)) return out;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (IGNORE_DIRS.has(entry.name)) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walkFiles(full, out);
    } else if (CHECK_EXTS.has(path.extname(entry.name))) {
      if (/\.(test|spec)\.(ts|tsx)$/.test(entry.name)) {
        continue;
      }
      out.push(full);
    }
  }
  return out;
}

function stripComments(line) {
  return line.replace(/\/\/.*$/, '');
}

const files = walkFiles(srcRoot);
const violations = [];

for (const file of files) {
  const rel = path.relative(srcRoot, file);
  const content = fs.readFileSync(file, 'utf8');
  const isApiFile = rel === 'api' || rel.startsWith(`api${path.sep}`);

  // 1. 检查多行/单行直接从 react-router-dom 导入裸导航原语
  if (!ROUTER_IMPORT_WHITELIST.has(rel)) {
    const importMatches = content.matchAll(new RegExp(DIRECT_ROUTER_IMPORT_RE.source, 'gs'));
    for (const m of importMatches) {
      const specifiers = m[1]
        .split(',')
        .map((s) => s.trim().replace(/^type\s+/, '').split(/\s+as\s+/)[0].trim())
        .filter(Boolean);
      const banned = specifiers.filter((sym) => BANNED_ROUTER_SYMBOLS.includes(sym));
      if (banned.length > 0) {
        const lineNo = content.slice(0, m.index).split('\n').length;
        violations.push({
          file: path.join('frontend', 'src', rel),
          line: lineNo,
          rule: 'no-raw-router-navigation',
          detail: `禁止直接导入 react-router-dom 的 ${banned.join(', ')}，请改用 ModuleLink 或 useModuleNavigate`,
        });
      }
    }
  }

  // 2. 逐行检查原生 href / window.location / window.open 硬编码模块路由，以及业务层直读 __POWERED_BY_PORTAL__
  const lines = content.split('\n');
  lines.forEach((rawLine, idx) => {
    const line = stripComments(rawLine);
    if (!isApiFile) {
      if (RAW_HREF_MODULE_ROUTE_RE.test(line)) {
        violations.push({
          file: path.join('frontend', 'src', rel),
          line: idx + 1,
          rule: 'no-raw-href-module-route',
          detail: '禁止使用原生 <a href="/..."> 跳转模块内路由，请改用 <ModuleLink to="/...">',
        });
      }
      RAW_HREF_MODULE_ROUTE_RE.lastIndex = 0;

      if (RAW_WINDOW_NAV_MODULE_ROUTE_RE.test(line)) {
        violations.push({
          file: path.join('frontend', 'src', rel),
          line: idx + 1,
          rule: 'no-raw-window-module-route',
          detail: '禁止向 window.location / window.open 传入未解析的模块内路由字面量，请先经 useModulePath/resolveModulePath 处理或改用 useModuleNavigate',
        });
      }
      RAW_WINDOW_NAV_MODULE_ROUTE_RE.lastIndex = 0;

      if (!PORTAL_FLAG_WHITELIST.has(rel) && PORTAL_GLOBAL_RE.test(line)) {
        violations.push({
          file: path.join('frontend', 'src', rel),
          line: idx + 1,
          rule: 'no-direct-portal-flag',
          detail: '禁止在非 api/ 业务层直接读取 __POWERED_BY_PORTAL__，请使用 ModuleUserContext / ModuleLink / useModuleNavigate / useModulePath',
        });
      }
    }
  });
}

if (violations.length > 0) {
  console.error(`❌ ModuleRouteGuard 检出 ${violations.length} 处路由前缀风险:`);
  for (const v of violations) {
    console.error(`  - ${v.file}:${v.line} [${v.rule}] ${v.detail}`);
  }
  process.exit(1);
}

console.log(`✅ ModuleRouteGuard passed (${files.length} frontend files checked).`);
