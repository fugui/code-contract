import React from 'react';

// 画布含跨域微前端所需的内联 Worker，首次进入拓扑才加载。
const ArchTopologyTabPane = React.lazy(() => import('../ArchitectureWorkbenchPage/ArchTopologyTabPane'));

export const TopologyWorkbenchPage: React.FC = () => {
  return (
    <div
      className="code-workbench-page code-topology-workbench"
      data-testid="topology-workbench-page"
    >
      <React.Suspense fallback={<p role="status">正在加载架构拓扑…</p>}>
        <ArchTopologyTabPane />
      </React.Suspense>
    </div>
  );
};

export default TopologyWorkbenchPage;
