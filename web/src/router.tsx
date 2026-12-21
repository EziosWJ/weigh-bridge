import { createBrowserRouter, Navigate } from "react-router-dom";
import { RequireAuth } from "@/components/auth/require-auth";
import { WorkbenchShell } from "@/pages/weighing/workbench-shell";
import { AppShell } from "@/components/layout/app-shell";
import { LoginPage } from "@/pages/login";
import { NotFoundPage } from "@/pages/not-found";
import { RequireMessageAdmin } from "@/components/auth/require-message-admin";
import { HomeRedirect } from "@/components/auth/home-redirect";

export const router = createBrowserRouter([
  { path: "/weighing/design-demo", hydrateFallbackElement: <main role="status" className="p-4 text-sm">正在加载设计预览…</main>,
    lazy: () => import("@/pages/weighing/design-demo").then(module => ({ Component: module.WorkbenchDesignDemoPage })),
  },
  { path: "/weighing/workbench", hydrateFallbackElement: <main role="status" className="p-4 text-sm text-text-tertiary">正在加载工作台…</main>, element: <RequireAuth><WorkbenchShell /></RequireAuth>,
    children: [{ index: true, lazy: () => import("@/pages/weighing/workbench").then(module => ({ Component: module.WeighingWorkbenchPage })) }],
  },
  {
    path: "/login",
    element: <LoginPage />,
  },
  {
    path: "/",
    hydrateFallbackElement: (
      <main className="flex min-h-screen items-center justify-center bg-background text-sm text-text-tertiary" role="status">
        正在加载页面…
      </main>
    ),
    element: (
      <RequireAuth>
        <AppShell />
      </RequireAuth>
    ),
    children: [
      { path: "weighing", element: <Navigate to="/weighing/tasks" replace /> },
      // Legacy link from the retired independent menu; the only editable entry
      // is 系统管理 → 配置管理.
      { path: "weighing/site-config", element: <Navigate to="/system/local-identity" replace /> },
      { path: "weighing/sites", element: <Navigate to="/weighing/tasks" replace /> },
      { path: "weighing/cameras", lazy: () => import("@/pages/cameras").then(module => ({ Component: module.CamerasPage })) },
      { path: "weighing/tasks", lazy: () => import("@/pages/weighing/tasks").then((module) => ({ Component: module.WeighingTasksPage })) },
      { path: "weighing/mobile-handoffs", lazy: () => import("@/pages/weighing/mobile-handoffs").then((module) => ({ Component: module.MobileHandoffsPage })) },
      { path: "weighing/tasks/:id", lazy: () => import("@/pages/weighing/tasks").then((module) => ({ Component: module.WeighingTaskDetailPage })) },
      { path: "weighing/originals", lazy: () => import("@/pages/weighing/originals").then((module) => ({ Component: module.WeighingOriginalsPage })) },
      { path: "weighing/tickets", lazy: () => import("@/pages/weighing/tickets").then((module) => ({ Component: module.WeighingTicketsPage })) },
      { path: "weighing/tickets/:id", lazy: () => import("@/pages/weighing/tickets").then((module) => ({ Component: module.WeighingTicketDetailPage })) },
      { path: "weighing/tickets/:id/preview", lazy: () => import("@/pages/weighing/tickets").then((module) => ({ Component: module.WeighingTicketPreviewPage })) },
      { path: "weighing/materials", lazy: async () => {
        const { WeighingMaterialsPage } = await import("@/pages/weighing/materials");
        return { element: <WeighingMaterialsPage key="materials" /> };
      } },
      { path: "weighing/materials/new", lazy: () => import("@/pages/weighing/materials").then((module) => ({ Component: module.WeighingMaterialEditPage })) },
      { path: "weighing/materials/:id/edit", lazy: () => import("@/pages/weighing/materials").then((module) => ({ Component: module.WeighingMaterialEditPage })) },
      { path: "weighing/parties", lazy: async () => {
        const { WeighingMaterialsPage } = await import("@/pages/weighing/materials");
        return { element: <WeighingMaterialsPage key="parties" parties /> };
      } },
      { path: "weighing/parties/new", lazy: () => import("@/pages/weighing/materials").then((module) => ({ Component: module.WeighingPartyEditPage })) },
      { path: "weighing/parties/:id/edit", lazy: () => import("@/pages/weighing/materials").then((module) => ({ Component: module.WeighingPartyEditPage })) },
      { path: "weighing/categories", lazy: () => import("@/pages/weighing/materials").then((module) => ({ Component: module.WeighingCategoriesPage })) },
      { path: "weighing/sync", element: <Navigate to="/weighing/sync/tickets" replace /> },
      { path: "weighing/sync/tickets", lazy: () => import("@/pages/weighing/sync/tickets").then((module) => ({ Component: module.SyncTicketsPage })) },
      { path: "weighing/sync/tickets/:id", lazy: () => import("@/pages/weighing/sync/detail").then((module) => ({ Component: module.SyncTicketDetailPage })) },
      { path: "weighing/sync/master", lazy: () => import("@/pages/weighing/sync/master").then((module) => ({ Component: module.SyncMasterPage })) },
      { path: "weighing/sync/connection", lazy: () => import("@/pages/weighing/sync/connection").then((module) => ({ Component: module.CloudConnectionPage })) },
      { path: "weighing/sync/logs", lazy: () => import("@/pages/system/logs/sync-logs").then((module) => ({ Component: module.SystemSyncLogsPage })) },
      {
        index: true,
        element: <HomeRedirect />,
      },
      {
        path: "dashboard",
        lazy: () => import("@/pages/dashboard").then((module) => ({ Component: module.DashboardPage })),
      },
      {
        path: "system/user",
        lazy: () => import("@/pages/system/users").then((module) => ({ Component: module.UsersPage })),
      },
      {
        path: "system/agent-maintenance",
        lazy: () => import("@/pages/agent-maintenance").then((module) => ({ Component: module.AgentMaintenancePage })),
      },
      {
        path: "system/wecom-bot",
        lazy: () => import("@/pages/wecom-bot").then((module) => ({ Component: module.WeComBotPage })),
      },
      {
        path: "forms/basic",
        lazy: () => import("@/pages/form-example").then((module) => ({ Component: module.FormExamplePage })),
      },
      {
        path: "examples/list",
        lazy: () => import("@/pages/examples/list-demo").then((module) => ({ Component: module.ListDemoPage })),
      },
      {
        path: "examples/tree",
        lazy: () => import("@/pages/examples/tree-demo").then((module) => ({ Component: module.TreeDemoPage })),
      },
      {
        path: "examples/tree-table",
        lazy: () => import("@/pages/examples/tree-table-demo").then((module) => ({ Component: module.TreeTableDemoPage })),
      },
      {
        path: "examples/detail",
        lazy: () => import("@/pages/examples/detail-demo").then((module) => ({ Component: module.DetailDemoPage })),
      },
      {
        path: "examples/file-upload",
        lazy: () => import("@/pages/examples/file-upload-demo").then((module) => ({ Component: module.FileUploadDemoPage })),
      },
      {
        path: "examples/browse-picker",
        lazy: () => import("@/pages/examples/browse-picker-demo").then((module) => ({ Component: module.BrowsePickerDemoPage })),
      },
      {
        path: "settings",
        lazy: () => import("@/pages/settings").then((module) => ({ Component: module.SettingsPage })),
      },
      {
        path: "system",
        element: <Navigate to="/system/user" replace />,
      },
      {
        path: "system/dept",
        lazy: () => import("@/pages/system/depts").then((module) => ({ Component: module.SystemDeptsPage })),
      },
      {
        path: "system/dict",
        lazy: () => import("@/pages/system/dicts").then((module) => ({ Component: module.SystemDictsPage })),
      },
      { path: "system/local-identity", lazy: () => import("@/pages/system/configs/maintenance-pages").then(m => ({ Component: m.LocalIdentityPage })) },
      { path: "system/ticket-sequence", lazy: () => import("@/pages/system/configs/maintenance-pages").then(m => ({ Component: m.TicketSequencePage })) },
      { path: "system/ticket-title", lazy: () => import("@/pages/system/configs/maintenance-pages").then(m => ({ Component: m.TicketTitlePage })) },
      {
        path: "system/config",
        lazy: () => import("@/pages/system/configs").then((module) => ({ Component: module.SystemConfigsPage })),
      },
      {
        path: "system/role",
        lazy: () => import("@/pages/system/roles").then((module) => ({ Component: module.SystemRolesPage })),
      },
      {
        path: "system/menu",
        lazy: () => import("@/pages/system/menus").then((module) => ({ Component: module.SystemMenusPage })),
      },
      {
        path: "system/login-log",
        lazy: () => import("@/pages/system/logs/login-logs").then((module) => ({ Component: module.SystemLoginLogsPage })),
      },
      {
        path: "system/sync-log",
        element: <Navigate to="/weighing/sync/logs" replace />,
      },
      {
        path: "system/oper-log",
        lazy: () => import("@/pages/system/logs/oper-logs").then((module) => ({ Component: module.SystemOperLogsPage })),
      },
      {
        path: "system/file",
        lazy: () => import("@/pages/system/files").then((module) => ({ Component: module.SystemFilesPage })),
      },
      {
        path: "notifications",
        lazy: () => import("@/pages/notifications").then((module) => ({ Component: module.NotificationsPage })),
      },
      {
        path: "notifications/:id",
        lazy: () => import("@/pages/notifications").then((module) => ({ Component: module.NotificationsPage })),
      },
      {
        path: "system/notification",
        lazy: async () => {
          const { NotificationManagePage } = await import("@/pages/system/notifications");
          return { element: <RequireMessageAdmin resource="通知"><NotificationManagePage /></RequireMessageAdmin> };
        },
      },
      { path: "announcements", lazy: () => import("@/pages/announcements").then((module) => ({ Component: module.AnnouncementsPage })) },
      {
        path: "system/announcement",
        lazy: async () => {
          const { AnnouncementManagePage } = await import("@/pages/system/announcements");
          return { element: <RequireMessageAdmin resource="公告"><AnnouncementManagePage /></RequireMessageAdmin> };
        },
      },
      {
        path: "monitor/server",
        lazy: () => import("@/pages/monitor/server").then((module) => ({ Component: module.ServerMonitoringPage })),
      },
      {
        path: "account/profile",
        lazy: () => import("@/pages/account-profile").then((module) => ({ Component: module.AccountProfilePage })),
      },
      {
        path: "account/change-password",
        lazy: () => import("@/pages/change-password").then((module) => ({ Component: module.ChangePasswordPage })),
      },
      {
        path: "*",
        element: <NotFoundPage />,
      },
    ],
  },
]);
