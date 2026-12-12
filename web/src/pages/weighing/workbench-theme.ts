export type WorkbenchTheme = 'light' | 'dark';

export const WORKBENCH_THEME_STORAGE_KEY = 'weighbridge.workbench.theme';

export function readWorkbenchTheme(): WorkbenchTheme {
  try {
    return window.localStorage.getItem(WORKBENCH_THEME_STORAGE_KEY) === 'dark' ? 'dark' : 'light';
  } catch {
    return 'light';
  }
}

export function applyWorkbenchTheme(theme: WorkbenchTheme) {
  document.documentElement.dataset.workbenchTheme = theme;
  document.documentElement.style.colorScheme = theme;
}

export function clearWorkbenchTheme() {
  delete document.documentElement.dataset.workbenchTheme;
  document.documentElement.style.colorScheme = '';
}

export function saveWorkbenchTheme(theme: WorkbenchTheme) {
  try {
    window.localStorage.setItem(WORKBENCH_THEME_STORAGE_KEY, theme);
  } catch {
    // 隐私模式或存储被禁用时仅当前会话生效。
  }
}
