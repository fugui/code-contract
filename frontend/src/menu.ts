import type { SubMenuItem, MenuGroup, ModuleMenuConfig } from '@code/common';
import { MODULE_KEY, MODULE_TITLE, MODULE_BASE_PATH } from './constants';

export type { SubMenuItem, MenuGroup, ModuleMenuConfig };

export interface ContractMenuConfig extends ModuleMenuConfig {
  defaultPath?: string;
}

export const DEFAULT_ENTRY_PATH = `${MODULE_BASE_PATH}/dashboard`;
export const DEFAULT_STANDALONE_PATH = '/dashboard';

// 标准侧边栏菜单契约（由 CodeBench 宿主在运行时通过 remoteEntry.js -> ./menu 动态拉取）
// 六组十七项，模块参数配置仅管理员可见。
export const contractMenuConfig: ContractMenuConfig = {
  moduleKey: MODULE_KEY,
  moduleName: MODULE_TITLE,
  defaultPath: DEFAULT_ENTRY_PATH,
  groups: [
    {
      title: '总览',
      items: [
        {
          path: '/dashboard',
          label: '工作台',
          icon: 'M3 13h8V3H3v10zm0 8h8v-6H3v6zm10 0h8V11h-8v10zm0-18v6h8V3h-8z',
        },
      ],
    },
    {
      title: '接口与契约',
      items: [
        {
          path: '/proto-docs',
          label: '契约中心',
          icon: 'M12 6.253v13m0-13C10.832 5.477 9.246 5 7.5 5S4.168 5.477 3 6.253v13C4.168 18.477 5.754 18 7.5 18s3.332.477 4.5 1.253m0-13C13.168 5.477 14.754 5 16.5 5c1.747 0 3.332.477 4.5 1.253v13C19.832 18.477 18.247 18 16.5 18c-1.746 0-3.332.477-4.5 1.253',
        },
        {
          path: '/proto-pipeline',
          label: '契约入库',
          icon: 'M4 7v10c0 2.21 3.582 4 8 4s8-1.79 8-4V7M4 7c0 2.21 3.582 4 8 4s8-1.79 8-4M4 7c0-2.21 3.582-4 8-4s8 1.79 8 4m0 5c0 2.21-3.582 4-8 4s-8-1.79-8-4',
        },
        {
          path: '/event-contracts',
          label: '事件契约',
          icon: 'M4.9 19.1C1 15.2 1 8.8 4.9 4.9m2.8 11.4a6 6 0 010-8.5m8.5 8.5a6 6 0 000-8.5m2.9 11.3c3.9-3.9 3.9-10.2 0-14.1M12 12h.01',
        },
      ],
    },
    {
      title: '现网与架构',
      items: [
        {
          path: '/discovery',
          label: '现网发现',
          icon: 'M12 2a10 10 0 100 20 10 10 0 000-20zm3.5 6.5l-2.1 5.4-5.4 2.1 2.1-5.4 5.4-2.1z',
        },
        {
          path: '/proto-catalog',
          label: '服务对齐与认领',
          icon: 'M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-6 9l2 2 4-4',
        },
        {
          path: '/architecture',
          label: '架构模型',
          icon: 'M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10',
        },
        {
          path: '/topology',
          label: '架构拓扑',
          icon: 'M13 10V3L4 14h7v7l9-11h-7z',
        },
      ],
    },
    {
      title: '调用与回归',
      items: [
        {
          path: '/record',
          label: '调用录制',
          icon: 'M15 10l4.553-2.276A1 1 0 0121 8.618v6.764a1 1 0 01-1.447.894L15 14M5 18h8a2 2 0 002-2V8a2 2 0 00-2-2H5a2 2 0 00-2 2v8a2 2 0 002 2z',
        },
        {
          path: '/call-chains',
          label: '调用链分析',
          icon: 'M9 19v-6a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2a2 2 0 002-2zm0 0V9a2 2 0 012-2h2a2 2 0 012 2v10m-6 0a2 2 0 002 2h2a2 2 0 002-2m0 0V5a2 2 0 012-2h2a2 2 0 012 2v14a2 2 0 01-2 2h-2a2 2 0 01-2-2z',
        },
        {
          path: '/golden-suites',
          label: '黄金用例库',
          icon: 'M11.049 2.927c.3-.921 1.603-.921 1.902 0l1.519 4.674a1 1 0 00.95.69h4.915c.969 0 1.371 1.24.588 1.81l-3.976 2.888a1 1 0 00-.363 1.118l1.518 4.674c.3.922-.755 1.688-1.538 1.118l-3.976-2.888a1 1 0 00-1.176 0l-3.976 2.888c-.783.57-1.838-.197-1.538-1.118l1.518-4.674a1 1 0 00-.363-1.118l-3.976-2.888c-.784-.57-.38-1.81.588-1.81h4.914a1 1 0 00.951-.69l1.519-4.674z',
        },
        {
          path: '/replay',
          label: '重放与回归',
          icon: 'M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15',
        },
      ],
    },
    {
      title: '变更与门禁',
      items: [
        {
          path: '/proto-governance',
          label: 'MR 门禁与规范',
          icon: 'M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z',
        },
        {
          path: '/ci-gates',
          label: 'CI 回归门禁',
          icon: 'M9 12.75L11.25 15 15 9.75M21 12a9 9 0 11-18 0 9 9 0 0118 0z',
        },
        {
          path: '/proto-remediation',
          label: '源码整改建议',
          icon: 'M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z',
        },
      ],
    },
    {
      title: '环境与设置',
      items: [
        {
          path: '/agents',
          label: 'Agent 与进程',
          icon: 'M5 12h14M12 5l7 7-7 7',
        },
        {
          path: '/admin/settings',
          label: '模块参数配置',
          icon: 'M10.325 4.317c.426-1.756 2.924-1.756 3.35 0a1.724 1.724 0 002.573 1.066c1.543-.94 3.31.826 2.37 2.37a1.724 1.724 0 001.065 2.572c1.756.426 1.756 2.924 0 3.35a1.724 1.724 0 00-1.066 2.573c.94 1.543-.826 3.31-2.37 2.37a1.724 1.724 0 00-2.572 1.065c-.426 1.756-2.924 1.756-3.35 0a1.724 1.724 0 00-2.573-1.066c-1.543.94-3.31-.826-2.37-2.37a1.724 1.724 0 00-1.065-2.572c-1.756-.426-1.756-2.924 0-3.35a1.724 1.724 0 001.066-2.573c-.94-1.543.826-3.31 2.37-2.37.996.608 2.296.07 2.572-1.065z M15 12a3 3 0 11-6 0 3 3 0 016 0z',
          adminOnly: true,
        },
      ],
    },
  ],
};

export const menuGroups: MenuGroup[] = contractMenuConfig.groups;
export const menuItems: SubMenuItem[] = contractMenuConfig.groups.flatMap((group) => group.items);

type MenuChangeListener = (config: ModuleMenuConfig) => void;
const listeners = new Set<MenuChangeListener>();
let currentConfig: ModuleMenuConfig = contractMenuConfig;

export function subscribeMenuChanges(listener: MenuChangeListener): () => void {
  listeners.add(listener);
  listener(currentConfig);
  return () => {
    listeners.delete(listener);
  };
}

export function notifyMenuUpdated(nextConfig: ModuleMenuConfig): void {
  currentConfig = nextConfig;
  listeners.forEach((fn) => fn(currentConfig));
}

export default contractMenuConfig;
