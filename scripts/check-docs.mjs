import { readFileSync, readdirSync, existsSync } from 'node:fs';
import { dirname, basename, join, relative, resolve } from 'node:path';

const roadmap = 'docs/04-tasks/01-roadmap.md';
const archive = 'docs/04-tasks/02-archive/';
const index = 'docs/05-adr/00-index.md';
const errors = [];
const docs = new Map();

function collect(dir) {
  const numbers = new Set();
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const file = join(dir, entry.name);
    if (!entry.isDirectory() && !file.endsWith('.md')) continue;
    if (file !== 'docs/README.md') {
      const id = entry.name.match(/^(\d{2})-/)?.[1];
      if (!id || numbers.has(id)) errors.push(`${file} 缺少双位编号或编号重复`);
      numbers.add(id);
    }
    if (entry.isDirectory()) collect(file);
    else if (file.endsWith('.md')) docs.set(file, readFileSync(file, 'utf8'));
  }
}

collect('docs');
for (const file of ['README.md', 'AGENTS.md']) docs.set(file, readFileSync(file, 'utf8'));
const decisions = new Map();
const milestones = new Map();

for (const [file, text] of docs) {
  if (dirname(file) === dirname(index) && file !== index) {
    const id = 'ADR-' + basename(file).slice(0, 2);
    const status = text.match(/^- \*\*决策状态\*\*：`([^`]+)`/m)?.[1];
    if (!['Accepted', 'Partially Superseded', 'Proposed', 'Superseded', 'Rejected'].includes(status)) {
      errors.push(`${file} 缺少有效决策状态`);
    }
    decisions.set(id, file);
  }
  if (file.startsWith(archive)) {
    if (!/^## M\d+[a-z]?$/m.test(text)) errors.push(`${file} 缺少里程碑标题`);
    for (const [, id] of text.matchAll(/^## (M\d+[a-z]?)$/gm)) {
      if (milestones.has(id)) errors.push(`${file} 重复归档 ${id}`);
      milestones.set(id, file + '#' + id.toLowerCase());
    }
  }
}

for (const [file, text] of docs) {
  // 只检查仓库内的相对链接，跳过示例代码与相邻仓库。
  const body = text.replace(/^```[\s\S]*?^```.*$/gm, '');
  for (const [, link] of body.matchAll(/\]\(([^\s)]+)\)/g)) {
    if (/^(?:[a-z]+:|#|\/)/i.test(link)) continue;
    const [path, anchor] = link.split('#');
    const target = relative('.', resolve(dirname(file), path));
    if (target === '..' || target.startsWith('../')) continue;
    if (!existsSync(target)) errors.push(`${file} 链接失效 ${link}`);
    else if (anchor && target.startsWith(archive) &&
      milestones.get('M' + anchor.slice(1)) !== target + '#' + anchor) {
      errors.push(`${file} 归档锚点失效 ${link}`);
    }
  }
}

function checkIndex(file, entries) {
  const text = docs.get(file);
  if (!text) return errors.push(`缺少索引 ${file}`);
  for (const [id, target] of entries) {
    const link = `[${id}](./${relative(dirname(file), target)})`;
    if (text.split(link).length !== 2) errors.push(`${file} 应唯一收录 ${link}`);
  }
}

checkIndex(index, decisions);
checkIndex(roadmap, milestones);
if (errors.length) {
  console.error(errors.join('\n'));
  process.exitCode = 1;
} else {
  console.log(`文档检查通过，覆盖 ${decisions.size} 项决策和 ${milestones.size} 个归档里程碑`);
}
