/* eslint-disable react-refresh/only-export-components -- 浏览器夹具，非应用模块 */
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { ToastProvider } from '@/components/common/toast';
import { WorkbenchShell } from '@/pages/weighing/workbench-shell';
import { useWeighingStore } from '@/store/weighing-store';
import { Button } from '@/components/ui/button';
import '@/styles/globals.css';

const data = useWeighingStore.getState().data;


useWeighingStore.setState({
  ready: true,
  capabilities: {
    localSiteCode: 'F001',
    localScaleCode: 'WB01',
    configured: true,
    initialized: true,
    userId: 1,
    permissionCodes: ['weighing:read', 'weighing:confirm', 'weighing:takeover', 'weighing:manual-supplement'],
    sites: [{ id: 1, code: 'F001', name: '测试厂', enabled: 1, canOperate: true }],
    scales: [{ code: 'WB01', siteCode: 'F001', name: '测试磅', enabled: 1, siteName: '测试厂', canOperate: true }],
  },
  data: { ...data, owner: 'other', pending: null, config: { ...data.config, online: true, stable: true, weight: 18.5, role: 'operator' } },
});


const WorkbenchSample = () => (
  <div className="workbench-body">
    <div className="weighing-station weighing-camera-standard">
      <section className="weighing-camera">
        <div className="workbench-camera-toolbar"><span className="camera-source-label">入口相机</span></div>
        <div className="workbench-camera-stage">
          <div className="workbench-camera-feed camera-live-feed" data-camera-state="placeholder">
            <div className="camera-placeholder"><strong>等待现场画面</strong><p>视频源未配置，仍可继续人工核对</p></div>
          </div>
        </div>
        <div className="workbench-camera-evidence is-waiting">
          <div className="workbench-capture-heading"><h3>本次抓拍</h3><span className="workbench-capture-policy">自动抓拍</span><span className="workbench-capture-status">等待车辆定位</span></div>
        </div>
      </section>
      <div className="weighing-console">
        <section className="weighing-instrument">
          <div className="workbench-weighing-heading"><div className="workbench-weighing-title"><span className="workbench-stage-pill">首磅</span><span className="instrument-status-badge is-success"><span className="instrument-status-dot" aria-hidden />稳定</span></div></div>
          <div className="weighing-instrument-screen"><div className="instrument-reading"><div className="instrument-label"><span>实时重量</span><span className="instrument-source">刚刚上报</span></div><div className="weighing-readout"><strong><span className="weighing-readout-int">18</span><span className="weighing-readout-frac">.500</span></strong><span>吨</span></div></div></div>
        </section>
        <section className="weighing-vehicle-bar"><div>
          <div className="workbench-current-vehicle"><h2>车辆与运输资料</h2><span className="workbench-task-badge is-new">首磅</span></div>
          <div className="plate-field"><div className="plate-control"><div className="plate-entry"><button type="button" data-has-province="true">晋</button><div className="plate-number-wrap"><input className="plate-number" defaultValue="A12345" aria-label="车牌号" /></div></div></div><Button size="md">确认车辆</Button></div>
          <div className="workbench-waiting-queue"><div className="workbench-waiting-head"><div className="workbench-waiting-title"><h3>场内待回磅车辆</h3><span className="workbench-waiting-window">24小时内</span></div><span className="workbench-waiting-count">1</span></div><ul className="workbench-waiting-list"><li><button type="button" className="workbench-waiting-item is-recognized"><div className="workbench-waiting-main"><span className="workbench-waiting-plate">晋A88888</span><span className="workbench-waiting-recognized-badge">相机已识别</span><span className="workbench-waiting-material">玉米</span></div><div className="workbench-waiting-meta"><span className="workbench-waiting-weight">32.400 吨</span><span className="workbench-waiting-time">10:24</span></div></button></li></ul></div>
        </div></section>
        <section className="workbench-current-action"><div><div className="workbench-action-controls"><Button variant="primary" className="w-full">确认首磅并出单</Button></div></div></section>
      </div>
    </div>
  </div>
);

createRoot(document.getElementById('root')!).render(
  <ToastProvider>
    <MemoryRouter initialEntries={[{ pathname: '/weighing/workbench', search: '?scale=WB01' }]}>
      <Routes>
        <Route path="/weighing/workbench" element={<WorkbenchShell />}>
          <Route index element={<WorkbenchSample />} />
        </Route>
      </Routes>
    </MemoryRouter>
  </ToastProvider>,
);
