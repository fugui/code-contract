import React from 'react';
import { Link, type LinkProps } from 'react-router-dom';
import { useModuleUser } from '../context/ModuleUserContext';
import { resolveModuleTo } from '../hooks/useModulePath';

/**
 * 模块级统一链接组件：
 * 自动读取 ModuleUserContext.isEmbedded，在嵌入模式下补全 /<module_key> 前缀，
 * 在独立模式下剥离前缀并保留外链与 #anchor 原样透传。
 */
export const ModuleLink = React.forwardRef<HTMLAnchorElement, LinkProps>(
  ({ to, ...rest }, ref) => {
    const { isEmbedded } = useModuleUser();
    const resolvedTo = resolveModuleTo(to, isEmbedded);
    return <Link ref={ref} to={resolvedTo} {...rest} />;
  }
);

ModuleLink.displayName = 'ModuleLink';

export default ModuleLink;
