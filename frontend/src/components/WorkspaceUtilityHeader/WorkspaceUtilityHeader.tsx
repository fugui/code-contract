import React from 'react';
import { useLocation } from 'react-router-dom';
import { menuGroups } from '../../menu';
import { NotificationBell } from '../NotificationBell';
import { ProductSwitcher } from '../ProductSwitcher';
import { VersionSwitcher } from '../VersionSwitcher';
import { MODULE_TITLE } from '../../constants';

export interface WorkspaceUtilityHeaderProps {
  className?: string;
}

/**
 * 嵌入门户模式（isEmbedded=true）下的轻量模块工具条：
 * 负责在宿主框架内容区顶部挂载双模对称的全局产品切换器与 NotificationBell 收件箱入口。
 */
export const WorkspaceUtilityHeader: React.FC<WorkspaceUtilityHeaderProps> = ({ className }) => {
  const { pathname } = useLocation();
  const group = menuGroups.find((g) => g.items.some((item) => pathname.endsWith(item.path)));
  const current = group?.items.find((item) => pathname.endsWith(item.path));
  return (
    <div
      className={className ? `code-contract-utility-header ${className}` : 'code-contract-utility-header'}
      data-testid="workspace-utility-header"
    >
      <div className="code-contract-utility-header__brand">
        <span>{group && current ? [group.title, current.label].join(' / ') : MODULE_TITLE}</span>
      </div>
      <div className="code-contract-utility-header__actions">
        <ProductSwitcher />
        <VersionSwitcher />
        <NotificationBell />
      </div>
    </div>
  );
};

export default WorkspaceUtilityHeader;
