import { ipcRenderer, shell } from '../shared/ipc';
import state from './dashboardState';
import translations from '../shared/i18n';
import { bindMarkdownExternalLinks, renderMarkdownToSafeHtml } from '../shared/markdownRenderer';

let lblCurrentVersion: HTMLElement | null = null;
let btnCheckUpdate: HTMLButtonElement | null = null;
let lblBtnCheckUpdate: HTMLElement | null = null;
let iconCheckUpdate: HTMLElement | null = null;

let updateModal: HTMLElement | null = null;
let updateModalContainer: HTMLElement | null = null;
let updateModalCloseBtn: HTMLElement | null = null;
let updateModalIcon: HTMLElement | null = null;
let updateModalStatusTitle: HTMLElement | null = null;
let updateModalStatusMsg: HTMLElement | null = null;
let updateModalChangelogContainer: HTMLElement | null = null;
let updateModalChangelog: HTMLElement | null = null;
let updateModalProgressContainer: HTMLElement | null = null;
let updateModalProgressBarFill: HTMLElement | null = null;
let updateModalActions: HTMLElement | null = null;
let btnUpdateModalConfirm: HTMLButtonElement | null = null;
let btnUpdateModalCancel: HTMLButtonElement | null = null;

let latestUpdateAssets: any = null;
let latestReleaseVersion: string | null = null;
let downloadedInstallerPath: string | null = null;
let downloadedVersion: string | null = null;
let updaterState = 'idle';
let isManualCheck = false;
let isDownloading = false;
let isBackgroundDownloading = false;
let lastDownloadProgress: { percent?: number; downloaded?: number; total?: number } = { percent: 0 };
let isUpdaterEventsBound = false;
let autoCheckTimer: any = null;

function syncCheckUpdateButtonUI() {
    lblBtnCheckUpdate = document.getElementById('lblBtnCheckUpdate');
    iconCheckUpdate = document.getElementById('iconCheckUpdate');
    const dict = translations[state.currentLanguage] || {};

    if (isDownloading) {
        const pct = Math.max(0, Math.min(100, Number(lastDownloadProgress.percent ?? 0)));
        if (lblBtnCheckUpdate) {
            lblBtnCheckUpdate.textContent = `${dict.bgDownloadingBtn || '后台下载中'} ${pct}%`;
        }
        if (iconCheckUpdate) {
            iconCheckUpdate.classList.add('animate-spin');
        }
    } else {
        if (lblBtnCheckUpdate) {
            lblBtnCheckUpdate.textContent = dict.btnCheckUpdate || '检查更新';
        }
        if (iconCheckUpdate && updaterState !== 'checking') {
            iconCheckUpdate.classList.remove('animate-spin');
        }
    }
}

export function enterBackgroundDownload() {
    if (!isDownloading && updaterState !== 'downloading') {
        return;
    }
    isBackgroundDownloading = true;
    hideModal();
    syncCheckUpdateButtonUI();
}

export function getUpdaterSnapshot() {
    return {
        updaterState,
        isDownloading,
        isBackgroundDownloading,
        lastDownloadProgress: { ...lastDownloadProgress },
        latestReleaseVersion,
        downloadedInstallerPath,
        downloadedVersion,
    };
}

export function resetUpdaterStateForTest() {
    if (autoCheckTimer) {
        clearTimeout(autoCheckTimer);
        autoCheckTimer = null;
    }
    latestUpdateAssets = null;
    latestReleaseVersion = null;
    downloadedInstallerPath = null;
    downloadedVersion = null;
    updaterState = 'idle';
    isManualCheck = false;
    isDownloading = false;
    isBackgroundDownloading = false;
    lastDownloadProgress = { percent: 0 };
    isUpdaterEventsBound = false;
}

function formatVersion(ver?: string | null): string {
    if (!ver) return '';
    const trimmed = String(ver).trim();
    if (!trimmed) return '';
    const clean = trimmed.replace(/^v+/i, '');
    return clean ? `v${clean}` : '';
}

function showModal() {
    updateModal = document.getElementById('updateModal');
    updateModalContainer = document.getElementById('updateModalContainer');
    if (updateModal && updateModalContainer) {
        updateModal.classList.remove('opacity-0', 'pointer-events-none');
        updateModalContainer.classList.remove('scale-95');
        updateModalContainer.classList.add('scale-100');
    }
}

function hideModal() {
    updateModal = document.getElementById('updateModal');
    updateModalContainer = document.getElementById('updateModalContainer');
    if (updateModal && updateModalContainer) {
        updateModal.classList.add('opacity-0', 'pointer-events-none');
        updateModalContainer.classList.add('scale-95');
        updateModalContainer.classList.remove('scale-100');
    }
}

function renderReleaseNotes(
    container: HTMLElement,
    changelogEl: HTMLElement,
    rawNotes: unknown
) {
    bindMarkdownExternalLinks(changelogEl, (url) => shell.openExternal(url));
    const notesText = typeof rawNotes === 'string' ? rawNotes.trim() : '';
    const renderedHtml = notesText ? renderMarkdownToSafeHtml(notesText) : '';
    if (!renderedHtml) {
        container.classList.add('hidden');
        changelogEl.innerHTML = '';
        return;
    }
    container.classList.remove('hidden');
    changelogEl.innerHTML = renderedHtml;
}

export function setUpdaterUIState(uiState: string, info: any = {}) {
    updaterState = uiState;
    const dict = translations[state.currentLanguage] || {};

    lblCurrentVersion = document.getElementById('lblCurrentVersion');
    btnCheckUpdate = document.getElementById('btnCheckUpdate') as HTMLButtonElement | null;
    iconCheckUpdate = document.getElementById('iconCheckUpdate');

    updateModal = document.getElementById('updateModal');
    updateModalContainer = document.getElementById('updateModalContainer');
    updateModalCloseBtn = document.getElementById('updateModalCloseBtn');
    updateModalIcon = document.getElementById('updateModalIcon');
    updateModalStatusTitle = document.getElementById('updateModalStatusTitle');
    updateModalStatusMsg = document.getElementById('updateModalStatusMsg');
    updateModalChangelogContainer = document.getElementById('updateModalChangelogContainer');
    updateModalChangelog = document.getElementById('updateModalChangelog');
    updateModalProgressContainer = document.getElementById('updateModalProgressContainer');
    updateModalProgressBarFill = document.getElementById('updateModalProgressBarFill');
    updateModalActions = document.getElementById('updateModalActions');
    btnUpdateModalConfirm = document.getElementById('btnUpdateModalConfirm') as HTMLButtonElement | null;
    btnUpdateModalCancel = document.getElementById('btnUpdateModalCancel') as HTMLButtonElement | null;

    if (!updateModal || !updateModalContainer || !updateModalIcon || !updateModalStatusTitle || 
        !updateModalStatusMsg || !updateModalChangelogContainer || !updateModalChangelog || 
        !updateModalProgressContainer || !updateModalProgressBarFill || !updateModalActions || 
        !btnUpdateModalCancel || !btnUpdateModalConfirm) {
        return;
    }

    // Reset default visibility/states
    updateModalChangelogContainer.classList.add('hidden');
    updateModalChangelog.innerHTML = '';
    bindMarkdownExternalLinks(updateModalChangelog, (url) => shell.openExternal(url));
    updateModalProgressContainer.classList.add('hidden');
    updateModalActions.classList.add('hidden');
    btnUpdateModalCancel.classList.remove('hidden');
    btnUpdateModalConfirm.classList.remove('hidden');
    if (updateModalCloseBtn) {
        updateModalCloseBtn.classList.remove('pointer-events-none', 'opacity-50');
    }

    if (uiState === 'idle') {
        hideModal();
    } else if (uiState === 'checking') {
        if (isManualCheck) {
            showModal();
            updateModalIcon.textContent = 'sync';
            updateModalIcon.className = 'material-symbols-outlined text-[36px] text-primary animate-spin';
            updateModalStatusTitle.textContent = dict.checkingUpdates || '正在检查更新...';
            updateModalStatusMsg.textContent = '';
            
            // Allow cancelling check
            updateModalActions.classList.remove('hidden');
            btnUpdateModalConfirm.classList.add('hidden');
            btnUpdateModalCancel.textContent = dict.btnClose || '关闭';
            btnUpdateModalCancel.onclick = () => {
                hideModal();
                setUpdaterUIState('idle');
            };
        }
    } else if (uiState === 'update-available') {
        latestReleaseVersion = info.latestVersion || latestReleaseVersion;
        showModal();
        updateModalIcon.textContent = 'rocket_launch';
        updateModalIcon.className = 'material-symbols-outlined text-[36px] text-amber-500 animate-none';
        updateModalStatusTitle.textContent = `${dict.updateAvailable || '发现新版本可用！'} (${formatVersion(info.latestVersion)})`;
        updateModalStatusMsg.textContent = `${dict.currentVersionLabel || '当前版本'}: ${formatVersion(info.currentVersion)}`;
        
        renderReleaseNotes(updateModalChangelogContainer, updateModalChangelog, info.releaseNotes);

        updateModalActions.classList.remove('hidden');
        btnUpdateModalConfirm.textContent = dict.btnUpdateNow || '立即更新';
        btnUpdateModalConfirm.className = 'px-4 py-2 text-[12px] font-bold bg-primary text-white hover:bg-primary/90 rounded-lg transition-colors shadow-sm cursor-pointer';
        btnUpdateModalConfirm.onclick = async () => {
            if (latestUpdateAssets) {
                isBackgroundDownloading = false;
                isDownloading = true;
                lastDownloadProgress = { percent: 0 };
                setUpdaterUIState('downloading', { percent: 0 });
                try {
                    const res = await ipcRenderer.invoke('app:start-download-update', latestUpdateAssets, latestReleaseVersion || '');
                    if (res && typeof res === 'object' && res.error) {
                        isDownloading = false;
                        isBackgroundDownloading = false;
                        syncCheckUpdateButtonUI();
                        setUpdaterUIState('error', { message: res.error });
                    }
                } catch (err: any) {
                    isDownloading = false;
                    isBackgroundDownloading = false;
                    syncCheckUpdateButtonUI();
                    setUpdaterUIState('error', { message: err?.message || String(err) });
                }
            }
        };

        btnUpdateModalCancel.textContent = dict.btnUpdateLater || '暂不更新';
        btnUpdateModalCancel.onclick = () => {
            hideModal();
            setUpdaterUIState('idle');
        };
    } else if (uiState === 'no-update') {
        if (isManualCheck) {
            showModal();
            updateModalIcon.textContent = 'check_circle';
            updateModalIcon.className = 'material-symbols-outlined text-[36px] text-emerald-500 animate-none';
            updateModalStatusTitle.textContent = dict.alreadyLatest || '已是最新版本';
            updateModalStatusMsg.textContent = `${dict.currentVersionLabel || '当前版本'}: ${formatVersion(info.currentVersion || '1.0.4')}`;
            
            updateModalActions.classList.remove('hidden');
            btnUpdateModalConfirm.classList.add('hidden');
            btnUpdateModalCancel.textContent = dict.btnClose || '关闭';
            btnUpdateModalCancel.onclick = () => {
                hideModal();
                setUpdaterUIState('idle');
            };
        }
    } else if (uiState === 'downloading') {
        isDownloading = true;
        if (info && info.percent !== undefined) {
            lastDownloadProgress = { ...lastDownloadProgress, ...info };
        }
        if (!isBackgroundDownloading) {
            showModal();
        }

        updateModalIcon.textContent = 'download';
        updateModalIcon.className = 'material-symbols-outlined text-[36px] text-primary animate-bounce';
        updateModalStatusTitle.textContent = dict.downloadingUpdate || '正在下载更新包...';
        
        const percent = Math.max(0, Math.min(100, Number(lastDownloadProgress.percent || 0)));
        const verLabel = formatVersion(latestReleaseVersion);
        updateModalStatusMsg.textContent = verLabel ? `${verLabel} · Progress: ${percent}%` : `Progress: ${percent}%`;
        
        updateModalProgressContainer.classList.remove('hidden');
        updateModalProgressBarFill.style.width = `${percent}%`;

        updateModalActions.classList.remove('hidden');
        btnUpdateModalConfirm.classList.add('hidden');
        btnUpdateModalCancel.textContent = dict.btnBackgroundDownload || '后台下载';
        btnUpdateModalCancel.onclick = () => {
            enterBackgroundDownload();
        };
        syncCheckUpdateButtonUI();
    } else if (uiState === 'downloaded') {
        isDownloading = false;
        isBackgroundDownloading = false;
        syncCheckUpdateButtonUI();
        showModal();
        updateModalIcon.textContent = 'download_done';
        updateModalIcon.className = 'material-symbols-outlined text-[36px] text-emerald-500 animate-none';
        updateModalStatusTitle.textContent = info.alreadyDownloaded
            ? (dict.cachedUpdateReady || '已下载最新版本，是否立即重启安装？')
            : (dict.downloadComplete || '下载完成，是否立即重启安装？');

        const readyVer = formatVersion(info.latestVersion || downloadedVersion);
        updateModalStatusMsg.textContent = readyVer
            ? `${dict.readyVersionLabel || '就绪版本'}: ${readyVer}`
            : '';

        renderReleaseNotes(updateModalChangelogContainer, updateModalChangelog, info.releaseNotes);
        
        updateModalActions.classList.remove('hidden');
        btnUpdateModalConfirm.textContent = dict.btnRestartNow || '立即重启';
        btnUpdateModalConfirm.className = 'px-4 py-2 text-[12px] font-bold bg-emerald-600 text-white hover:bg-emerald-700 rounded-lg transition-colors shadow-sm cursor-pointer';
        btnUpdateModalConfirm.onclick = () => {
            if (downloadedInstallerPath) {
                ipcRenderer.send('app:install-update', downloadedInstallerPath);
            }
        };

        btnUpdateModalCancel.textContent = dict.btnLaterRestart || '稍后重启';
        btnUpdateModalCancel.onclick = () => {
            hideModal();
            setUpdaterUIState('idle');
        };
    } else if (uiState === 'error') {
        isDownloading = false;
        isBackgroundDownloading = false;
        syncCheckUpdateButtonUI();
        showModal();
        updateModalIcon.textContent = 'error';
        updateModalIcon.className = 'material-symbols-outlined text-[36px] text-rose-500 animate-none';
        updateModalStatusTitle.textContent = dict.updateFailed || '更新失败';
        updateModalStatusMsg.textContent = info.message || 'Unknown error occurred.';
        
        updateModalActions.classList.remove('hidden');
        btnUpdateModalConfirm.classList.add('hidden');
        btnUpdateModalCancel.textContent = dict.btnClose || '关闭';
        btnUpdateModalCancel.onclick = () => {
            hideModal();
            setUpdaterUIState('idle');
        };
    }
}

export async function initAppVersion() {
    lblCurrentVersion = document.getElementById('lblCurrentVersion');
    try {
        const ver = await ipcRenderer.invoke('app:get-version');
        if (lblCurrentVersion) {
            lblCurrentVersion.textContent = formatVersion(ver);
        }
    } catch (err) {
        console.error('Failed to get app version:', err);
    }
}

export async function initAboutPanelEvents() {
    lblCurrentVersion = document.getElementById('lblCurrentVersion');
    btnCheckUpdate = document.getElementById('btnCheckUpdate') as HTMLButtonElement | null;
    lblBtnCheckUpdate = document.getElementById('lblBtnCheckUpdate');
    iconCheckUpdate = document.getElementById('iconCheckUpdate');

    // 1. 初始化关于页面的版本号显示与按钮状态同步
    await initAppVersion();
    syncCheckUpdateButtonUI();

    // 2. 绑定检查更新按钮的点击事件
    if (btnCheckUpdate) {
        btnCheckUpdate.onclick = async () => {
            if (isDownloading) {
                isBackgroundDownloading = false;
                setUpdaterUIState('downloading', lastDownloadProgress);
                return;
            }
            isManualCheck = true;
            if (iconCheckUpdate) iconCheckUpdate.classList.add('animate-spin');
            setUpdaterUIState('checking');
            try {
                const res = await ipcRenderer.invoke('app:check-for-updates', true);
                if (res && typeof res === 'object' && res.error) {
                    setUpdaterUIState('error', { message: res.error });
                }
            } catch (err: any) {
                setUpdaterUIState('error', { message: err?.message || String(err) });
            } finally {
                if (!isDownloading && iconCheckUpdate) {
                    iconCheckUpdate.classList.remove('animate-spin');
                }
            }
        };
    }
}

export function initUpdaterEvents(options?: { skipStartupAutoCheck?: boolean }) {
    updateModalCloseBtn = document.getElementById('updateModalCloseBtn');
    updateModalChangelog = document.getElementById('updateModalChangelog');
    bindMarkdownExternalLinks(updateModalChangelog, (url) => shell.openExternal(url));
    if (updateModalCloseBtn && !(updateModalCloseBtn as any)._updaterCloseBound) {
        (updateModalCloseBtn as any)._updaterCloseBound = true;
        updateModalCloseBtn.addEventListener('click', () => {
            if (isDownloading || updaterState === 'downloading') {
                enterBackgroundDownload();
            } else {
                hideModal();
                setUpdaterUIState('idle');
            }
        });
    }

    if (isUpdaterEventsBound) {
        return;
    }
    isUpdaterEventsBound = true;

    ipcRenderer.on('app:update-available', (_event: any, data: any) => {
        latestUpdateAssets = data.assets;
        latestReleaseVersion = data.latestVersion || null;
        downloadedInstallerPath = null;
        downloadedVersion = null;
        setUpdaterUIState('update-available', data);
    });

    ipcRenderer.on('app:update-ready-to-install', (_event: any, data: any) => {
        isDownloading = false;
        isBackgroundDownloading = false;
        downloadedInstallerPath = data?.filePath || null;
        downloadedVersion = data?.latestVersion || null;
        latestReleaseVersion = data?.latestVersion || latestReleaseVersion;
        setUpdaterUIState('downloaded', {
            ...data,
            alreadyDownloaded: true,
        });
    });

    ipcRenderer.on('app:update-not-available', (_event: any, data: any) => {
        setUpdaterUIState('no-update', data);
    });

    ipcRenderer.on('app:download-progress', (_event: any, progress: any) => {
        setUpdaterUIState('downloading', progress);
    });

    ipcRenderer.on('app:download-complete', (_event: any, payload: any) => {
        const filePath = typeof payload === 'string' ? payload : (payload?.filePath || '');
        const version = typeof payload === 'object' && payload?.latestVersion ? payload.latestVersion : latestReleaseVersion;
        isDownloading = false;
        isBackgroundDownloading = false;
        downloadedInstallerPath = filePath || null;
        downloadedVersion = version || null;
        setUpdaterUIState('downloaded', {
            latestVersion: downloadedVersion,
            alreadyDownloaded: false,
        });
        // 不再自动弹出文件管理器定位安装包：
        // 弹出的资源管理器窗口会诱导用户手动双击 .exe，走无 /S 的交互式 NSIS 向导
        // （“Choose Install Location / Install”），破坏应用内无感静默更新。
        // 下载完成后唯一出口应为本弹窗的“立即重启”按钮，确保经 install_windows.go
        // 的 ShellExecuteW(runas, /S) 静默链路覆盖安装并自动重启新版本。
        if (filePath) {
            // 仅记录日志用于排障，不主动打开目录
            console.log('[Updater] 安装包已就绪（静默安装待触发）：', filePath);
        }
    });

    ipcRenderer.on('app:update-error', (_event: any, errMsg: string) => {
        setUpdaterUIState('error', { message: errMsg });
    });

    // 启动 5 秒后，在后台静默触发一次自动版本检查
    if (!options?.skipStartupAutoCheck) {
        autoCheckTimer = setTimeout(async () => {
            autoCheckTimer = null;
            isManualCheck = false;
            console.log('[Updater] Triggering automatic version check on startup...');
            try {
                await ipcRenderer.invoke('app:check-for-updates', false);
            } catch (err) {
                console.error('Failed auto version check on startup:', err);
            }
        }, 5000);
    }
}
