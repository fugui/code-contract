import type { ArchElementTreeNode, FunctionalGroupTreeNode, Module, Subsystem } from '../../types';

export function flattenElementsTree(nodes: ArchElementTreeNode[]): {
  subsystems: Subsystem[];
  modules: Module[];
  subMap: Map<string, Subsystem>;
  groupMap: Map<string, FunctionalGroupTreeNode>;
} {
  const subsystems: Subsystem[] = [];
  const modules: Module[] = [];
  const subMap = new Map<string, Subsystem>();
  const groupMap = new Map<string, FunctionalGroupTreeNode>();

  const walk = (node: ArchElementTreeNode, currentSub?: Subsystem, currentGrp?: FunctionalGroupTreeNode) => {
    if (node.type === 'subsystem') {
      const sub: Subsystem = {
        id: String(node.id),
        code: node.code || node.identifier,
        name: node.name,
        owner_id: node.owner_id ? String(node.owner_id) : undefined,
        owner_name: node.owner_name,
        layer_level: node.layer_level,
        description: node.description,
      };
      subsystems.push(sub);
      subMap.set(String(sub.id), sub);
      for (const ch of node.children || []) walk(ch, sub, undefined);
      return;
    }
    if (node.type === 'group') {
      const grp: FunctionalGroupTreeNode = {
        id: String(node.id),
        subsystem_id: currentSub?.id || String(node.subsystem_id || ''),
        parent_id: node.parent_id ? String(node.parent_id) : null,
        code: node.code || node.identifier,
        name: node.name,
        sort_order: 0,
        level: 1,
        path: '',
        description: node.description,
        module_count: (node.children || []).filter((c) => c.type === 'module').length,
      };
      groupMap.set(String(grp.id), grp);
      for (const ch of node.children || []) walk(ch, currentSub, grp);
      return;
    }
    if (node.type === 'module') {
      modules.push({
        id: String(node.id),
        subsystem_id: currentSub?.id || String(node.subsystem_id || ''),
        group_id: currentGrp?.id ?? null,
        code: node.code || node.identifier,
        name: node.name,
        module_kind: node.module_kind || 'BUSINESS',
        layer_level: node.layer_level,
        effective_layer: node.effective_layer,
        owner_id: node.owner_id ? String(node.owner_id) : undefined,
        owner_name: node.owner_name,
        status: node.status,
        repo_id: node.repo_id,
        subdirectory: node.subdirectory,
        artifacts: node.artifacts,
        fd_code: node.fd_code,
        related_developers: node.related_developers,
        bound_process_count: node.bound_process_count,
        service_count: node.service_count,
        recommendation_count: node.recommendation_count,
        description: node.description,
        subsystem: currentSub,
      });
    }
  };

  for (const root of nodes) walk(root);
  return { subsystems, modules, subMap, groupMap };
}
