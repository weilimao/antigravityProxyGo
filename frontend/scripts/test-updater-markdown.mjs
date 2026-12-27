// test-updater-markdown.mjs: 针对更新日志 Markdown 安全渲染、XSS 防护、真实 release-notes.md 数据
// 及 updaterController 弹窗集成与外链拦截的局部自动化测试（带临时目录彻底清理 Teardown）。
// 运行方式: node --test frontend/scripts/test-updater-markdown.mjs

import test from 'node:test';
import assert from 'node:assert/strict';
import { build } from '../node_modules/esbuild/lib/main.js';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const frontendRoot = path.resolve(__dirname, '..');
const repoRoot = path.resolve(frontendRoot, '..');
const tmpDir = mkdtempSync(path.join(tmpdir(), 'updater-md-test-'));

const mdOutfile = path.join(tmpDir, 'markdownRenderer.mjs');
const updaterOutfile = path.join(tmpDir, 'updaterController.mjs');
const stateOutfile = path.join(tmpDir, 'dashboardState.mjs');
const legacyTestOutfile = path.join(tmpDir, 'updaterController.test.mjs');

let mdMod;

test.before(async () => {
    await build({
        entryPoints: [path.join(frontendRoot, 'src/shared/markdownRenderer.ts')],
        bundle: true,
        format: 'esm',
        platform: 'node',
        outfile: mdOutfile,
    });
    await build({
        entryPoints: [path.join(frontendRoot, 'src/ui/updaterController.ts')],
        bundle: true,
        format: 'esm',
        platform: 'node',
        outfile: updaterOutfile,
    });
    await build({
        entryPoints: [path.join(frontendRoot, 'src/ui/dashboardState.ts')],
        bundle: true,
        format: 'esm',
        platform: 'node',
        outfile: stateOutfile,
    });
    await build({
        entryPoints: [path.join(frontendRoot, 'src/ui/__tests__/updaterController.test.ts')],
        bundle: true,
        format: 'esm',
        platform: 'node',
        outfile: legacyTestOutfile,
    });
    mdMod = await import(pathToFileURL(mdOutfile).href);
});

test.after(() => {
    rmSync(tmpDir, { recursive: true, force: true });
});

test('单元测试：标题、嵌套列表、任务列表、代码块、引用、分隔线与表格渲染', () => {
    const md = [
        '# 一级标题',
        '### v1.10.0 更新日志 ###',
        '### C# 保留井号',
        '',
        '- **一级项目**：说明',
        '  - **二级项目 A**：含 `inline_code_var` 与 `a/b`',
        '    - 三级嵌套子项',
        '  - [x] 已完成任务',
        '  - [ ] 待办任务',
        '',
        '3. 有序起始项',
        '4. 后续项',
        '',
        '> 引用第一行',
        '> 引用 **加粗** 第二行',
        '',
        '---',
        '',
        '```ts',
        'const x = "<script>alert(1)</script>";',
        '```',
        '',
        '| 列1 | 居中 | 右对齐 |',
        '| :--- | :---: | ---: |',
        '| `a\\|b` | **值** | 100 |',
    ].join('\n');

    const html = mdMod.renderMarkdownToSafeHtml(md);

    assert.ok(html.includes('<h1>一级标题</h1>'));
    assert.ok(html.includes('<h3>v1.10.0 更新日志</h3>'));
    assert.ok(html.includes('<h3>C# 保留井号</h3>'));
    assert.ok(html.includes('<ul><li><strong>一级项目</strong>：说明<ul><li><strong>二级项目 A</strong>：含 <code>inline_code_var</code> 与 <code>a/b</code><ul><li>三级嵌套子项</li></ul></li>'));
    assert.ok(html.includes('<li class="md-task-item"><input type="checkbox" class="md-task-checkbox" disabled checked />已完成任务</li>'));
    assert.ok(html.includes('<li class="md-task-item"><input type="checkbox" class="md-task-checkbox" disabled />待办任务</li>'));
    assert.ok(html.includes('<ol start="3"><li>有序起始项</li><li>后续项</li></ol>'));
    assert.ok(html.includes('<blockquote><p>引用第一行<br />引用 <strong>加粗</strong> 第二行</p></blockquote>'));
    assert.ok(html.includes('<hr />'));
    assert.ok(html.includes('<pre><code class="language-ts">const x = &quot;&lt;script&gt;alert(1)&lt;/script&gt;&quot;;</code></pre>'));
    assert.ok(html.includes('<div class="md-table-wrap"><table><thead><tr><th style="text-align:left">列1</th><th style="text-align:center">居中</th><th style="text-align:right">右对齐</th></tr></thead><tbody><tr><td style="text-align:left"><code>a|b</code></td><td style="text-align:center"><strong>值</strong></td><td style="text-align:right">100</td></tr></tbody></table></div>'));
});

test('逻辑测试：行内强调、词边界下划线保护、行内代码保护与链接/自动链接', () => {
    const md = [
        '变量 foo_bar_baz 不应斜体，但 _单独斜体_ 与 __单独粗体__ 与 *星号斜体* 与 ***粗斜体*** 与 ~~删除~~ 生效。',
        '多反引号 ``code with `tick` & <tag>`` 正常，反斜杠 \\*不斜体\\*。',
        '内嵌代码链接：[查看 **新版** `ConversationService`](https://github.com/weilimao/antigravityProxyGo/releases/tag/v1.10.0)。',
        '含括号网址：[Wiki](https://en.wikipedia.org/wiki/Markdown_(markup)) 与裸链接 https://example.com/a?x=1&y=2。',
        '尖括号邮箱：<mailto:dev@example.com> 与图片 ![架构图](https://example.com/pic.png)',
    ].join('\n\n');

    const html = mdMod.renderMarkdownToSafeHtml(md);

    assert.ok(html.includes('foo_bar_baz'), 'snake_case 不得被误转为斜体');
    assert.ok(!html.includes('foo<em>bar</em>baz'));
    assert.ok(html.includes('<em>单独斜体</em>'));
    assert.ok(html.includes('<strong>单独粗体</strong>'));
    assert.ok(html.includes('<em>星号斜体</em>'));
    assert.ok(html.includes('<strong><em>粗斜体</em></strong>'));
    assert.ok(html.includes('<del>删除</del>'));
    assert.ok(html.includes('<code>code with `tick` &amp; &lt;tag&gt;</code>'));
    assert.ok(html.includes('*不斜体*'));
    assert.ok(
        html.includes('<a href="https://github.com/weilimao/antigravityProxyGo/releases/tag/v1.10.0" target="_blank" rel="noopener noreferrer">查看 <strong>新版</strong> <code>ConversationService</code></a>。')
    );
    assert.ok(
        html.includes('<a href="https://en.wikipedia.org/wiki/Markdown_(markup)" target="_blank" rel="noopener noreferrer">Wiki</a>')
    );
    assert.ok(
        html.includes('<a href="https://example.com/a?x=1&amp;y=2" target="_blank" rel="noopener noreferrer">https://example.com/a?x=1&amp;y=2</a>。')
    );
    assert.ok(
        html.includes('<a href="mailto:dev@example.com" target="_blank" rel="noopener noreferrer">dev@example.com</a>')
    );
    assert.ok(
        html.includes('<img src="https://example.com/pic.png" alt="架构图" loading="lazy" />')
    );
});

test('安全测试：XSS 注入、非法协议链接与空值边界全面防护', () => {
    assert.strictEqual(mdMod.renderMarkdownToSafeHtml(''), '');
    assert.strictEqual(mdMod.renderMarkdownToSafeHtml('   \r\n\t  '), '');
    assert.strictEqual(mdMod.sanitizeMarkdownHref('javascript:alert(1)'), null);
    assert.strictEqual(mdMod.sanitizeMarkdownHref('java\tscript:alert(1)'), null);
    assert.strictEqual(mdMod.sanitizeMarkdownHref('data:text/html,<script>alert(1)</script>'), null);
    assert.strictEqual(mdMod.sanitizeMarkdownHref('vbscript:msgbox(1)'), null);
    assert.strictEqual(mdMod.sanitizeMarkdownHref('file:///C:/Windows/win.ini'), null);
    assert.strictEqual(mdMod.sanitizeMarkdownHref('https://github.com/weilimao'), 'https://github.com/weilimao');

    const malicious = [
        '<script>alert("xss")</script>',
        '<img src=x onerror=alert(1)>',
        '<a href="javascript:alert(1)">raw-a</a>',
        '[点我](javascript:alert(1))',
        '[控制字符](java\tscript:alert(1))',
        '[数据协议](data:text/html,<script>alert(1)</script>)',
        '![坏图](javascript:alert(1))',
    ].join('\n');

    const html = mdMod.renderMarkdownToSafeHtml(malicious);
    assert.ok(!html.includes('<script>'), '不得保留可执行 script 标签');
    assert.ok(!html.includes('<img '), '不得保留原始或非法协议 img 标签');
    assert.ok(!html.includes('<a '), '非法协议链接不得渲染为 a 标签');
    assert.ok(!/javascript:/i.test(html.replace(/&lt;.*?&gt;/g, '')), '非转义文本中不得出现 javascript: 协议');
    assert.ok(html.includes('&lt;script&gt;alert(&quot;xss&quot;)&lt;/script&gt;'));
    assert.ok(html.includes('点我'));
});

test('数据测试：项目真实 release-notes.md（含 CRLF）完整准确渲染', () => {
    const rawNotes = readFileSync(path.join(repoRoot, 'release-notes.md'), 'utf8');
    const crlfNotes = rawNotes.replace(/\r?\n/g, '\r\n');

    const htmlUnix = mdMod.renderMarkdownToSafeHtml(rawNotes);
    const htmlCrlf = mdMod.renderMarkdownToSafeHtml(crlfNotes);

    assert.strictEqual(htmlCrlf, htmlUnix, 'CRLF 与 LF 渲染结果应完全一致');
    assert.ok(htmlUnix.includes('<h3>v1.10.1 更新日志</h3>'), '应将三级标题渲染为 <h3>');
    assert.ok(htmlUnix.includes('<ul><li><strong>修复主子代理共享会话键导致超时自动压缩锚点被误删与活跃度污染</strong>'), '应渲染一级无序列表与粗体');
    assert.ok(htmlUnix.includes('<ul><li><strong>路由键与上下文状态键解耦</strong>'), '应正确渲染二级嵌套列表');
    assert.ok(htmlUnix.includes('<code>ContextKeyForPayload</code>'), '应渲染行内代码');
    assert.ok(htmlUnix.includes('<code>&lt;routingKey&gt;:sub:&lt;cascade8&gt;</code>'), '行内代码中的尖括号须正确转义');
    assert.ok(htmlUnix.includes('<code>504</code> / <code>499</code> / <code>502</code>'), '相邻行内代码应全部准确解析');
    assert.ok(!htmlUnix.includes('### v1.10.1'), '不应残留未解析的 Markdown 标题源码');
    assert.ok(!htmlUnix.includes('**修复'), '不应残留未解析的粗体源码符号');
});

test('集成测试：updaterController 渲染更新日志、状态切换清空及外链系统浏览器委托拦截', async () => {
    const originalWindow = globalThis.window;
    const originalDocument = globalThis.document;
    const originalLocalStorage = globalThis.localStorage;
    const originalRuntime = globalThis.runtime;
    const originalGo = globalThis.go;

    const createClassList = (initial = []) => {
        const set = new Set(initial);
        return {
            add: (...cls) => cls.forEach((c) => set.add(c)),
            remove: (...cls) => cls.forEach((c) => set.delete(c)),
            contains: (c) => set.has(c),
        };
    };

    const makeElement = (id, initialClasses = []) => {
        const listeners = {};
        const el = {
            id,
            className: initialClasses.join(' '),
            classList: createClassList(initialClasses),
            textContent: '',
            innerHTML: '',
            style: {},
            onclick: null,
            addEventListener: (ev, fn) => {
                if (!listeners[ev]) listeners[ev] = [];
                listeners[ev].push(fn);
            },
            dispatchEvent: (ev, eventObj) => {
                (listeners[ev] || []).forEach((fn) => fn(eventObj));
            },
        };
        return el;
    };

    const elements = {
        lblCurrentVersion: makeElement('lblCurrentVersion'),
        btnCheckUpdate: makeElement('btnCheckUpdate'),
        lblBtnCheckUpdate: makeElement('lblBtnCheckUpdate'),
        iconCheckUpdate: makeElement('iconCheckUpdate'),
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

    const openedUrls = [];
    const eventBus = {};
    const storage = new Map();

    try {
        globalThis.localStorage = {
            getItem: (k) => storage.get(k) || null,
            setItem: (k, v) => storage.set(k, String(v)),
            removeItem: (k) => storage.delete(k),
            clear: () => storage.clear(),
        };
        globalThis.document = {
            getElementById: (id) => elements[id] || null,
        };
        globalThis.window = globalThis;
        globalThis.runtime = {
            BrowserOpenURL: (url) => openedUrls.push(url),
            EventsOnMultiple: (eventName, cb) => {
                if (!eventBus[eventName]) eventBus[eventName] = [];
                eventBus[eventName].push(cb);
                return () => {};
            },
            EventsOff: () => {},
        };
        globalThis.go = {
            main: {
                App: {
                    IPCInvoke: async () => JSON.stringify(true),
                    IPCSend: async () => {},
                },
            },
        };

        const stateMod = await import(pathToFileURL(stateOutfile).href);
        stateMod.default.currentLanguage = 'zh';
        const updaterMod = await import(pathToFileURL(updaterOutfile).href);
        updaterMod.resetUpdaterStateForTest();
        updaterMod.initUpdaterEvents({ skipStartupAutoCheck: true });

        // 1. 触发 update-available，验证 Markdown 渲染
        (eventBus['app:update-available'] || []).forEach((fn) => fn({
            currentVersion: 'v1.9.2',
            latestVersion: 'v1.10.0',
            releaseNotes: '### v1.10.0\n\n- **新特性**：查看 [发布详情](https://github.com/weilimao/antigravityProxyGo/releases)\n  - 子项 `code`',
            assets: [{ name: 'setup.exe', size: 100 }],
        }));

        assert.strictEqual(elements.updateModalChangelogContainer.classList.contains('hidden'), false);
        assert.ok(elements.updateModalChangelog.innerHTML.includes('<h3>v1.10.0</h3>'));
        assert.ok(elements.updateModalChangelog.innerHTML.includes('<ul><li><strong>新特性</strong>：查看 <a href="https://github.com/weilimao/antigravityProxyGo/releases"'));
        assert.ok(elements.updateModalChangelog.innerHTML.includes('<ul><li>子项 <code>code</code></li></ul>'));

        // 2. 再次进入 update-available，验证外链委托不会重复绑定
        updaterMod.setUpdaterUIState('update-available', {
            currentVersion: 'v1.9.2',
            latestVersion: 'v1.10.0',
            releaseNotes: '[GitHub](https://github.com/weilimao/antigravityProxyGo)',
        });

        let defaultPrevented = false;
        const fakeAnchor = {
            getAttribute: (name) => (name === 'href' ? 'https://github.com/weilimao/antigravityProxyGo' : null),
        };
        elements.updateModalChangelog.dispatchEvent('click', {
            target: { closest: (sel) => (sel === 'a[href]' ? fakeAnchor : null) },
            preventDefault: () => { defaultPrevented = true; },
        });

        assert.strictEqual(defaultPrevented, true, '点击外链应阻止默认 WebView 跳转');
        assert.deepStrictEqual(openedUrls, ['https://github.com/weilimao/antigravityProxyGo'], '应仅触发一次外部浏览器打开');

        // 3. 拦截非法协议链接（即使手动伪造 DOM href）
        let badPrevented = false;
        elements.updateModalChangelog.dispatchEvent('click', {
            target: {
                closest: () => ({ getAttribute: () => 'javascript:alert(1)' }),
            },
            preventDefault: () => { badPrevented = true; },
        });
        assert.strictEqual(badPrevented, true);
        assert.strictEqual(openedUrls.length, 1, '非法协议不得调用 BrowserOpenURL');

        // 4. 纯空白日志应隐藏并清空
        updaterMod.setUpdaterUIState('update-available', {
            currentVersion: 'v1.9.2',
            latestVersion: 'v1.10.0',
            releaseNotes: '   \n\t  ',
        });
        assert.strictEqual(elements.updateModalChangelogContainer.classList.contains('hidden'), true);
        assert.strictEqual(elements.updateModalChangelog.innerHTML, '');

        // 5. 切回 idle 状态应清空日志容器
        updaterMod.setUpdaterUIState('downloaded', {
            latestVersion: 'v1.10.0',
            alreadyDownloaded: true,
            releaseNotes: '- **已缓存更新**',
        });
        assert.ok(elements.updateModalChangelog.innerHTML.includes('<strong>已缓存更新</strong>'));

        updaterMod.setUpdaterUIState('idle');
        assert.strictEqual(elements.updateModalChangelogContainer.classList.contains('hidden'), true);
        assert.strictEqual(elements.updateModalChangelog.innerHTML, '');
    } finally {
        globalThis.window = originalWindow;
        globalThis.document = originalDocument;
        globalThis.localStorage = originalLocalStorage;
        globalThis.runtime = originalRuntime;
        globalThis.go = originalGo;
    }
});

test('回归测试：既有 updaterController.test.ts 后台下载与直达安装全流程通过', async () => {
    const { execFileSync } = await import('node:child_process');
    const out = execFileSync(process.execPath, [legacyTestOutfile], { encoding: 'utf8' });
    assert.ok(out.includes('更新控制器后台下载与直达安装测试全部通过'), `回归测试输出异常: ${out}`);
});
