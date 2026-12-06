import React from 'react';
import { AlertTriangle, Boxes, RefreshCw } from 'lucide-react';
import { useProductContext } from '../../context/ProductContext';
import './ProductSwitcher.css';

export interface ProductSwitcherProps {
  className?: string;
}

/**
 * 全局产品上下文切换器（ADR-36 §7.1）：
 * - 单产品模式下自动选中并展示只读产品徽章（禁止无意义下拉）；
 * - 多产品模式下展示下拉框与各产品统计摘要，切换后刷新 URL 参数与全站上下文；
 * - 无产品配置时引导管理员前往 CodeBench 平台补齐产品节点。
 */
export const ProductSwitcher: React.FC<ProductSwitcherProps> = ({ className }) => {
  const {
    products,
    activeProductId,
    activeProduct,
    loading,
    singleProductMode,
    selectProduct,
    reloadProducts,
  } = useProductContext();

  const rootClass = className ? `prod-switcher ${className}` : 'prod-switcher';

  if (loading && products.length === 0) {
    return (
      <div className={rootClass} data-testid="product-switcher-loading">
        <span className="prod-switcher__badge">
          <Boxes size={14} className="prod-switcher__icon" />
          <span>加载产品域...</span>
        </span>
      </div>
    );
  }

  if (products.length === 0) {
    return (
      <div className={rootClass} data-testid="product-switcher-empty">
        <span
          className="prod-switcher__empty"
          title="尚未在 CodeBench 平台配置逻辑架构 Product 根节点"
        >
          <AlertTriangle size={13} />
          <span>未配置产品域（请前往 CodeBench 维护）</span>
        </span>
        <button
          type="button"
          className="prod-switcher__refresh-btn"
          onClick={() => void reloadProducts()}
          title="重新检查产品列表"
        >
          <RefreshCw size={12} />
        </button>
      </div>
    );
  }

  if (singleProductMode || products.length === 1) {
    const only = activeProduct ?? products[0];
    return (
      <div className={rootClass} data-testid="product-switcher-single">
        <span
          className="prod-switcher__badge"
          title={`${only.name} (${only.identifier}) · ${only.subsystem_count} 子系统 / ${only.module_count} 模块 / ${only.agent_count} Agent`}
        >
          <Boxes size={14} className="prod-switcher__icon" />
          <span>{only.name}</span>
          <span className="prod-switcher__code">{only.identifier}</span>
          <span className="prod-switcher__stats">
            {only.subsystem_count}子系统 · {only.module_count}模块
          </span>
        </span>
      </div>
    );
  }

  return (
    <div className={rootClass} data-testid="product-switcher-multi">
      <Boxes size={14} className="prod-switcher__icon" />
      <select
        className="prod-switcher__select"
        aria-label="切换所属产品"
        data-testid="product-switcher-select"
        value={activeProductId ?? products[0]?.id ?? ''}
        onChange={(e) => {
          const nextId = Number(e.target.value);
          if (Number.isInteger(nextId) && nextId > 0) {
            selectProduct(nextId);
          }
        }}
      >
        {products.map((prod) => (
          <option key={prod.id} value={prod.id}>
            {prod.name} ({prod.identifier}) — {prod.subsystem_count}子系统/{prod.module_count}模块/{prod.agent_count}Agent
          </option>
        ))}
      </select>
    </div>
  );
};

export default ProductSwitcher;
