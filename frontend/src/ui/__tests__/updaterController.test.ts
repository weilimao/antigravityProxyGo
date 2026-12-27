// updaterController.test.ts: 针对后台下载、状态同步与已缓存安装包直达重启安装的局部测试
// 运行命令: npx tsx frontend/src/ui/__tests__/updaterController.test.ts

import assert from 'node:assert';

function createClassList(initial: string[] = []) {
  const set = new Set<string>(initial);
  return {
    add: (...cls: string[]) => cls.forEach((c) => set.add(c)),
    remove: (...cls: string[]) => cls.forEach((c) => set.delete(c)),
    contains: (c: string) => set.has(c),
    toggle: (c: string, force?: boolean) => {
      if (force === undefined) {
        if (set.has(c)) {
          set.delete(c);
          return false;
        }
        set.add(c);
        return true;
      }
      if (force) set.add(c);
      else set.delete(c);
      return force;
    },
  };
}

function makeElement(id: string, initialClasses: string[] = []) {
  const listeners: Record<string, Function[]> = {};
  const el: any = {
    id,
    className: initialClasses.join(' '),
    classList: createClassList(initialClasses),
    textContent: '',
    innerHTML: '',
    style: {} as Record<string, string>,
    onclick: null as Function | null,
    addEventListener: (event: string, fn: Function) => {
      if (!listeners[event]) listeners[event] = [];
      listeners[event].push(fn);
    },
    click: () => {
      if (typeof el.onclick === 'function') {
        el.onclick();
      }
      if (listeners['click']) {
        listeners['click'].forEach((fn) => fn());
      }
    },
  };
  return el;
}

const originalWindow = (globalThis as any).window;
const originalDocument = (globalThis as any).document;
const originalLocalStorage = (globalThis as any).localStorage;

async function runTests() {
  console.log('🧪 开始执行更新控制器后台下载与直达安装测试...');

  const eventBus: Record<string, Function[]> = {};
  const invokeCalls: Array<{ channel: string; args: any[] }> = [];
  const sendCalls: Array<{ channel: string; args: any[] }> = [];
  let invokeMockHandler: (channel: string, args: any[]) => Promise<any> = async () => true;

  const elements: Record<string, any> = {
    lblCurrentVersion: makeElement('lblCurrentVersion'),
    btnCheckUpdate: makeElement('btnCheckUpdate'),
    lblBtnCheckUpdate: makeElement('lblBtnCheckUpdate'),
    iconCheckUpdate: makeElement('iconCheckUpdate', ['material-symbols-outlined']),
    updateModal: makeElement('updateModal', ['opacity-0', 'pointer-events-none']),
    updateModalContainer: makeElement('updateModalContainer', ['scale-95']),
    updateModalCloseBtn: makeElement('updateModalCloseBtn'),
    updateModalIcon: makeElement('updateModalIcon'),
    updateModalStatusTitle: makeElement('updateModalStatusTitle'),
    updateModalStatusMsg: makeElement('updateModalStatusMsg'),
    updateModalChangelogContainer: makeElement('updateModalChangelogContainer', ['hidden']),
    updateModalChangelog: makeElement('updateModalChangelog'),
    updateModalProgressContainer: makeElement('updateModalProgressContainer', ['hidden']),
    updateModalProgressBarFill: makeElement('updateModalProgressBarFill'),
    updateModalActions: makeElement('updateModalActions', ['hidden']),
    btnUpdateModalConfirm: makeElement('btnUpdateModalConfirm'),
    btnUpdateModalCancel: makeElement('btnUpdateModalCancel'),
  };

  const storage = new Map<string, string>();
  (globalThis as any).localStorage = {
    getItem: (k: string) => storage.get(k) || null,
    setItem: (k: string, v: string) => storage.set(k, String(v)),
    removeItem: (k: string) => storage.delete(k),
    clear: () => storage.clear(),
  };

  (globalThis as any).document = {
    getElementById: (id: string) => elements[id] || null,
  };

  (globalThis as any).window = globalThis;
  (globalThis as any).runtime = {
    EventsOnMultiple: (eventName: string, cb: Function) => {
      if (!eventBus[eventName]) eventBus[eventName] = [];
      eventBus[eventName].push(cb);
      return () => {
        const list = eventBus[eventName] || [];
        const idx = list.indexOf(cb);
        if (idx >= 0) list.splice(idx, 1);
      };
    },
    EventsOff: () => {},
  };
  (globalThis as any).go = {
    main: {
      App: {
        IPCInvoke: async (channel: string, argsJSON: string) => {
          const args = JSON.parse(argsJSON);
          invokeCalls.push({ channel, args });
          const res = await invokeMockHandler(channel, args);
          return JSON.stringify(res);
        },
        IPCSend: async (channel: string, argsJSON: string) => {
          const args = JSON.parse(argsJSON);
          sendCalls.push({ channel, args });
        },
      },
    },
  };

  const emitBackend = (eventName: string, ...args: any[]) => {
    const handlers = eventBus[eventName] || [];
    handlers.forEach((h) => h(...args));
  };

  const isModalVisible = () => !elements.updateModal.classList.contains('opacity-0');

  try {
    const stateMod = await import('../dashboardState');
    stateMod.default.currentLanguage = 'zh';

    const updaterMod = await import('../updaterController');
    updaterMod.resetUpdaterStateForTest();
    updaterMod.initUpdaterEvents({ skipStartupAutoCheck: true });
    await updaterMod.initAboutPanelEvents();

    // 1. 收到新版本通知，点击「在应用内更新」开始下载，再点击「后台下载」
    emitBackend('app:update-available', {
      currentVersion: 'v1.0.0',
      latestVersion: 'v1.0.5',
      releaseNotes: '### v1.0.5 更新日志\n\n- **修复问题**：优化 `update.go` 逻辑',
      assets: [{ name: 'antigravity-proxy-1.0.5-setup.exe', size: 1024 }],
    });
    assert.strictEqual(isModalVisible(), true, '发现新版本时应打开弹窗');
    assert.strictEqual(
      elements.updateModalChangelogContainer.classList.contains('hidden'),
      false,
      '有更新日志时应展示日志容器'
    );
    assert.ok(
      elements.updateModalChangelog.innerHTML.includes('<h3>v1.0.5 更新日志</h3>'),
      '更新日志应渲染为 Markdown HTML 标题而非源码'
    );
    assert.ok(
      elements.updateModalChangelog.innerHTML.includes('<strong>修复问题</strong>')
        && elements.updateModalChangelog.innerHTML.includes('<code>update.go</code>'),
      '更新日志应正确渲染粗体与行内代码'
    );

    let downloadResolve: (val: any) => void = () => {};
    invokeMockHandler = async (channel) => {
      if (channel === 'app:start-download-update') {
        return new Promise((resolve) => {
          downloadResolve = resolve;
        });
      }
      if (channel === 'app:get-version') return '1.0.0';
      return true;
    };

    // 触发开始下载（不阻塞）
    elements.btnUpdateModalConfirm.click();
    assert.strictEqual(isModalVisible(), true, '开始下载时弹窗应显示');
    assert.strictEqual(
      elements.btnUpdateModalCancel.textContent,
      '后台下载',
      '下载中取消按钮应展示为「后台下载」'
    );
    assert.strictEqual(
      elements.updateModalCloseBtn.classList.contains('pointer-events-none'),
      false,
      '下载中右上角关闭按钮应可点击以切入后台下载'
    );

    // 点击「后台下载」按钮
    elements.btnUpdateModalCancel.click();
    assert.strictEqual(isModalVisible(), false, '点击后台下载后弹窗应隐藏');
    assert.strictEqual(updaterMod.getUpdaterSnapshot().isBackgroundDownloading, true);

    // 2. 后台下载期间收到进度事件，弹窗保持隐藏，关于页按钮同步百分比
    emitBackend('app:download-progress', { percent: 42, downloaded: 420, total: 1000 });
    assert.strictEqual(isModalVisible(), false, '后台下载收到进度更新时不应弹出弹窗');
    assert.strictEqual(elements.updateModalProgressBarFill.style.width, '42%');
    assert.strictEqual(elements.lblBtnCheckUpdate.textContent, '后台下载中 42%');

    // 3. 后台下载期间再次点击「检查更新」，应直接重新唤起进度弹窗而不发 check-for-updates
    const beforeCheckInvokeCount = invokeCalls.filter((c) => c.channel === 'app:check-for-updates').length;
    elements.btnCheckUpdate.click();
    const afterCheckInvokeCount = invokeCalls.filter((c) => c.channel === 'app:check-for-updates').length;
    assert.strictEqual(afterCheckInvokeCount, beforeCheckInvokeCount, '后台下载中点击检查更新不应重复请求服务端');
    assert.strictEqual(isModalVisible(), true, '点击后应恢复显示下载进度弹窗');
    assert.strictEqual(updaterMod.getUpdaterSnapshot().isBackgroundDownloading, false);

    // 再次切回后台，模拟下载完成事件自动弹出重启安装弹窗
    elements.updateModalCloseBtn.click();
    assert.strictEqual(isModalVisible(), false, '通过关闭按钮也应能切回后台下载');
    downloadResolve('C:\\Temp\\antigravity-proxy-1.0.5-setup.exe');
    emitBackend('app:download-complete', 'C:\\Temp\\antigravity-proxy-1.0.5-setup.exe');
    await new Promise((r) => setTimeout(r, 0));

    assert.strictEqual(isModalVisible(), true, '后台下载完成后应自动弹出下载完成弹窗');
    assert.strictEqual(elements.btnUpdateModalConfirm.textContent, '立即重启');
    assert.strictEqual(elements.btnUpdateModalCancel.textContent, '稍后重启');
    assert.strictEqual(elements.lblBtnCheckUpdate.textContent, '检查更新', '下载完成后检查更新按钮文案应恢复');

    // 4. 点击「稍后重启」，之后再次点击「检查更新」且服务端返回 app:update-ready-to-install 时直接弹出安装
    elements.btnUpdateModalCancel.click();
    assert.strictEqual(isModalVisible(), false, '点击稍后重启后弹窗应关闭');

    invokeMockHandler = async (channel) => {
      if (channel === 'app:check-for-updates') {
        emitBackend('app:update-ready-to-install', {
          currentVersion: 'v1.0.0',
          latestVersion: 'v1.0.5',
          releaseNotes: 'Cached release notes',
          filePath: 'C:\\Temp\\antigravity-proxy-1.0.5-setup.exe',
        });
        return true;
      }
      return true;
    };

    await elements.btnCheckUpdate.onclick();
    assert.strictEqual(isModalVisible(), true, '发现已有下载的最新版本时应直接弹出安装弹窗');
    assert.strictEqual(elements.updateModalStatusTitle.textContent, '已下载最新版本，是否立即重启安装？');
    assert.strictEqual(elements.btnUpdateModalConfirm.textContent, '立即重启');
    assert.strictEqual(
      elements.updateModalChangelog.innerHTML,
      '<p>Cached release notes</p>',
      '已下载直达安装弹窗同样应渲染 Markdown 日志'
    );

    // 点击「立即重启」触发 app:install-update
    elements.btnUpdateModalConfirm.click();
    const installSend = sendCalls.find((c) => c.channel === 'app:install-update');
    assert.ok(installSend, '点击立即重启应发送 app:install-update');
    assert.strictEqual(installSend.args[0], 'C:\\Temp\\antigravity-proxy-1.0.5-setup.exe');

    console.log('✅ 更新控制器后台下载与直达安装测试全部通过！');
  } finally {
    (globalThis as any).window = originalWindow;
    (globalThis as any).document = originalDocument;
    (globalThis as any).localStorage = originalLocalStorage;
  }
}

runTests().catch((err) => {
  console.error('❌ 测试失败:', err);
  process.exit(1);
});
