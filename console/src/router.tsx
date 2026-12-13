import { useEffect } from "react";
import {
  createRootRoute,
  createRoute,
  lazyRouteComponent,
  redirect,
  useParams,
  useNavigate,
} from "@tanstack/react-router";
import { RootLayout } from "./layouts/RootLayout";
import { WorkspaceLayout } from "./layouts/WorkspaceLayout";
import { SignInPage } from "./pages/SignInPage";
import { LogoutPage } from "./pages/LogoutPage";
import { AcceptInvitationPage } from "./pages/AcceptInvitationPage";
import { CreateWorkspacePage } from "./pages/CreateWorkspacePage";
import { DashboardPage } from "./pages/DashboardPage";
import { WorkspaceSettingsPage } from "./pages/WorkspaceSettingsPage";
import { ContactsPage } from "./pages/ContactsPage";
import { ListsPage } from "./pages/ListsPage";
import { FileManagerPage } from "./pages/FileManagerPage";
import { TemplatesPage } from "./pages/TemplatesPage";
import { BroadcastsPage } from "./pages/BroadcastsPage";
import { AutomationsPage } from "./pages/AutomationsPage";
import { TransactionalNotificationsPage } from "./pages/TransactionalNotificationsPage";
import { listPageText, listPageTags } from "./utils/listPageSearch";
import { LogsPage } from "./pages/LogsPage";
import { DeliverabilityPage } from "./pages/DeliverabilityPage";
import { AnalyticsPage } from "./pages/AnalyticsPage";
import { WebAnalyticsPage } from "./pages/WebAnalyticsPage";
import { WebAnalyticsLivePage } from "./pages/WebAnalyticsLivePage";
import {
  DATE_PRESETS,
  type ComparisonMode,
  type DatePreset,
} from "./components/web_analytics/lib/types";
import {
  WEB_ANALYTICS_TABS,
  type WebAnalyticsSearch,
} from "./components/web_analytics/context";
import { DebugSegmentPage } from "./pages/DebugSegmentPage";
import { BlogPage } from "./pages/BlogPage";
import SetupWizard from "./pages/SetupWizard";
import { createRouter } from "@tanstack/react-router";
import type { TrackingConsentFilter } from "./services/api/contacts";

export interface ContactsSearch {
  email?: string;
  external_id?: string;
  first_name?: string;
  last_name?: string;
  full_name?: string;
  phone?: string;
  country?: string;
  language?: string;
  list_id?: string;
  contact_list_status?: string;
  tracking_opens_consent?: TrackingConsentFilter;
  tracking_clicks_consent?: TrackingConsentFilter;
  segments?: string[];
  limit?: number;
}

const trackingConsentFilters: readonly TrackingConsentFilter[] = ["granted", "denied", "unknown"];

// An unknown value would make the API refuse the whole list request.
function trackingConsentFilter(value: unknown): TrackingConsentFilter | undefined {
  return trackingConsentFilters.find((v) => v === value);
}

export interface SignInSearch {
  email?: string;
  // OIDC failure flag (non-secret enum). The success one-time code arrives in the
  // URL fragment (#oidc_code=…), which is NOT a search param, so it is not listed here.
  oidc_error?: string;
}

export interface AcceptInvitationSearch {
  token?: string;
}

export interface BlogSearch {
  status?: string;
  category_id?: string;
}

export interface FileManagerSearch {
  path?: string;
}

export interface BroadcastsSearch {
  status?: string;
  q?: string;
  category?: string;
  tags?: string[];
  sender?: string;
}

export interface TemplatesSearch {
  category?: string;
  q?: string;
  tags?: string[];
}

// The lists page's list state, so a filtered view can be shared as a link.
export interface ListsSearch {
  q?: string;
  category?: string;
  tags?: string[];
  visibility?: "public" | "private";
}

// The transactional notifications page's list state, so a filtered view can be
// shared as a link.
export interface TransactionalSearch {
  q?: string;
  tags?: string[];
}

// The automations page's list state, so a filtered view can be shared as a link.
export interface AutomationsSearch {
  q?: string;
  status?: string[];
  category?: string;
  tags?: string[];
  sort?: string;
  page?: number;
  pageSize?: number;
  view?: "table" | "cards";
  group?: boolean;
}

// Create the root route
const rootRoute = createRootRoute({
  component: RootLayout,
});

// Create the index route
const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/",
  component: DashboardPage,
});

// Create the signin route
const signinRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/signin",
  component: SignInPage,
  validateSearch: (search: Record<string, unknown>): SignInSearch => ({
    email: search.email as string | undefined,
    oidc_error:
      typeof search.oidc_error === "string" ? search.oidc_error : undefined,
  }),
});

// Create the logout route
const logoutRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/logout",
  component: LogoutPage,
});

// Create the setup wizard route
const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/setup",
  component: SetupWizard,
});

// Create the accept invitation route
const acceptInvitationRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/accept-invitation",
  component: AcceptInvitationPage,
  validateSearch: (
    search: Record<string, unknown>,
  ): AcceptInvitationSearch => ({
    token: search.token as string | undefined,
  }),
});

// Create the workspace create route
const workspaceCreateRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/workspace/create",
  component: CreateWorkspacePage,
});

// Create the workspace route
const workspaceRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/console/workspace/$workspaceId",
  component: WorkspaceLayout,
});

// Create the default workspace route (redirects to analytics/dashboard)
const workspaceIndexRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/",
  component: AnalyticsPage,
});

// Create workspace child routes
const workspaceBroadcastsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/broadcasts",
  component: BroadcastsPage,
  validateSearch: (search: Record<string, unknown>): BroadcastsSearch => {
    return {
      status: listPageText(search.status),
      q: listPageText(search.q),
      category: listPageText(search.category),
      tags: listPageTags(search.tags),
      sender: listPageText(search.sender),
    };
  },
});

export const workspaceAutomationsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/automations",
  component: AutomationsPage,
  validateSearch: (search: Record<string, unknown>): AutomationsSearch => {
    // Coerce every param to a clean value so a hand-written or shared URL can never
    // feed a non-string or a wrong shape into the page (the default JSON.parse-based
    // parser coerces number-looking values and repeats to arrays).
    const text = (value: unknown): string | undefined => {
      const single = Array.isArray(value) ? value[0] : value;
      if (typeof single !== "string") return undefined;
      const trimmed = single.trim();
      return trimmed === "" ? undefined : trimmed;
    };
    const list = (value: unknown): string[] | undefined => {
      const values = Array.isArray(value)
        ? value
        : value === undefined || value === null
          ? []
          : [value];
      const cleaned = values
        .filter((v): v is string => typeof v === "string" && v.trim() !== "")
        .map((v) => v.trim());
      return cleaned.length > 0 ? cleaned : undefined;
    };
    const page = Number(search.page);
    const pageSize = Number(search.pageSize);
    return {
      q: text(search.q),
      status: list(search.status),
      category: text(search.category),
      tags: list(search.tags),
      sort: text(search.sort),
      page:
        Number.isInteger(page) && page > 1 ? page : undefined,
      pageSize:
        Number.isInteger(pageSize) && [25, 50, 100].includes(pageSize)
          ? pageSize
          : undefined,
      // Both views survive validation, so a shared table link opens the table even
      // for a browser that remembers cards (the page lets the URL win).
      view:
        search.view === "table" || search.view === "cards"
          ? search.view
          : undefined,
      group: search.group === true || search.group === "true",
    };
  },
});

const workspaceListsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/lists",
  component: ListsPage,
  validateSearch: (search: Record<string, unknown>): ListsSearch => {
    return {
      q: listPageText(search.q),
      category: listPageText(search.category),
      tags: listPageTags(search.tags),
      visibility:
        search.visibility === "public" || search.visibility === "private"
          ? search.visibility
          : undefined,
    };
  },
});

export const workspaceFileManagerRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/file-manager",
  component: FileManagerPage,
  validateSearch: (search: Record<string, unknown>): FileManagerSearch => ({
    path: search.path as string | undefined,
  }),
});

const workspaceTransactionalNotificationsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/transactional-notifications",
  component: TransactionalNotificationsPage,
  validateSearch: (search: Record<string, unknown>): TransactionalSearch => {
    return {
      q: listPageText(search.q),
      tags: listPageTags(search.tags),
    };
  },
});

// The tab is typed; the message tab's own filters (is_failed and friends) pass
// through untouched, since that tab reads them straight off the location.
export type LogsSearch = { tab?: string } & Record<string, unknown>;

const workspaceLogsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/logs",
  component: LogsPage,
  validateSearch: (search: Record<string, unknown>): LogsSearch => ({
    ...search,
    tab: typeof search.tab === "string" ? search.tab : undefined,
  }),
});

export const workspaceContactsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/contacts",
  component: ContactsPage,
  validateSearch: (search: Record<string, unknown>): ContactsSearch => ({
    email: search.email as string | undefined,
    external_id: search.external_id as string | undefined,
    first_name: search.first_name as string | undefined,
    last_name: search.last_name as string | undefined,
    full_name: search.full_name as string | undefined,
    phone: search.phone as string | undefined,
    country: search.country as string | undefined,
    language: search.language as string | undefined,
    list_id: search.list_id as string | undefined,
    contact_list_status: search.contact_list_status as string | undefined,
    tracking_opens_consent: trackingConsentFilter(search.tracking_opens_consent),
    tracking_clicks_consent: trackingConsentFilter(search.tracking_clicks_consent),
    segments: Array.isArray(search.segments)
      ? (search.segments as string[])
      : search.segments
        ? [search.segments as string]
        : undefined,
    limit: search.limit ? Number(search.limit) : 10,
  }),
});

// eslint-disable-next-line react-refresh/only-export-components -- Internal redirect component
const WorkspaceSettingsRedirect = () => {
  const { workspaceId } = useParams({
    from: "/console/workspace/$workspaceId/settings",
  });
  const navigate = useNavigate();

  useEffect(() => {
    navigate({
      to: "/console/workspace/$workspaceId/settings/$section",
      params: { workspaceId, section: "team" },
      replace: true,
    });
  }, [workspaceId, navigate]);

  return null;
};

const workspaceSettingsRedirectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/settings",
  component: WorkspaceSettingsRedirect,
});

const workspaceSettingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/settings/$section",
  component: WorkspaceSettingsPage,
});

const workspaceTemplatesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/templates",
  component: TemplatesPage,
  validateSearch: (search: Record<string, unknown>): TemplatesSearch => {
    return {
      category: listPageText(search.category),
      q: listPageText(search.q),
      tags: listPageTags(search.tags),
    };
  },
});

const workspaceAnalyticsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/analytics",
  // The Dashboard under a second address: a saved link still arrives there.
  beforeLoad: ({ params }) => {
    throw redirect({
      to: "/console/workspace/$workspaceId",
      params: { workspaceId: params.workspaceId },
      replace: true,
    });
  },
});

// eslint-disable-next-line react-refresh/only-export-components -- Internal redirect component
const WebAnalyticsRedirect = () => {
  const { workspaceId } = useParams({
    from: "/console/workspace/$workspaceId/web-analytics",
  });
  const navigate = useNavigate();

  useEffect(() => {
    navigate({
      to: "/console/workspace/$workspaceId/web-analytics/$tab",
      params: { workspaceId, tab: "dashboard" },
      replace: true,
    });
  }, [workspaceId, navigate]);

  return null;
};

const workspaceWebAnalyticsRedirectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/web-analytics",
  component: WebAnalyticsRedirect,
});

const workspaceWebAnalyticsLiveRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/web-analytics/live",
  component: WebAnalyticsLivePage,
});

const workspaceWebAnalyticsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/web-analytics/$tab",
  component: WebAnalyticsPage,
  // An unknown section used to render the dashboard under whatever URL was
  // typed, so the address bar and the highlighted sidebar entry disagreed.
  // Rewrite it instead, and replace so Back leaves the section entirely.
  beforeLoad: ({ params }) => {
    if (!(WEB_ANALYTICS_TABS as readonly string[]).includes(params.tab)) {
      throw redirect({
        to: "/console/workspace/$workspaceId/web-analytics/$tab",
        params: { workspaceId: params.workspaceId, tab: "dashboard" },
        replace: true,
      });
    }
  },
  // Without coercion a numeric-looking value arrives as a number and the
  // string handling downstream (JSON.parse, split) throws on it.
  validateSearch: (search: Record<string, unknown>): WebAnalyticsSearch => {
    const text = (value: unknown): string | undefined => {
      if (value === undefined || value === null) return undefined;
      const trimmed = String(value).trim();
      return trimmed === "" ? undefined : trimmed;
    };
    const period = text(search.period);
    const comparison = text(search.comparison);
    const minSessions = Number(search.minSessions);

    return {
      period:
        period && DATE_PRESETS.includes(period as DatePreset)
          ? (period as DatePreset)
          : undefined,
      comparison:
        comparison === "previous_period" ||
        comparison === "previous_year" ||
        comparison === "none"
          ? (comparison as ComparisonMode)
          : undefined,
      customStart: text(search.customStart),
      customEnd: text(search.customEnd),
      filters: text(search.filters),
      metricFilters: text(search.metricFilters),
      minSessions:
        Number.isFinite(minSessions) && minSessions > 1
          ? minSessions
          : undefined,
      dimensions: text(search.dimensions),
      tag: text(search.tag),
    };
  },
});

const workspaceNewSegmentRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/debug-segment",
  component: DebugSegmentPage,
  // A developer's tool with made-up lists that saves nothing: it opens in development only.
  beforeLoad: ({ params }) => {
    if (import.meta.env.DEV) return;
    throw redirect({
      to: "/console/workspace/$workspaceId",
      params: { workspaceId: params.workspaceId },
      replace: true,
    });
  },
});

const workspaceBlogRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/blog",
  component: BlogPage,
  validateSearch: (search: Record<string, unknown>): BlogSearch => ({
    status: search.status as string | undefined,
    category_id: search.category_id as string | undefined,
  }),
});

const workspaceDeliverabilityRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/deliverability",
  component: DeliverabilityPage,
});

// Contacts > Import and validation. The whole area loads on demand, so the console's own bundle
// does not carry it: a layout with the header and the three tabs, and a page under each tab. The
// start page of an import sits beside the layout, without its header and tabs.
const workspaceImportAreaRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  id: "import-validation",
  component: lazyRouteComponent(
    () => import("./components/import_validation/ImportValidationLayout"),
    "ImportValidationLayout",
  ),
});

const workspaceImportsRoute = createRoute({
  getParentRoute: () => workspaceImportAreaRoute,
  path: "/contacts/import",
  component: lazyRouteComponent(
    () => import("./components/import_validation/ImportsTab"),
    "ImportsTab",
  ),
});

// A check chosen from the list or just started is `?job=<id>`: a job id, never an address.
const workspaceImportCheckRoute = createRoute({
  getParentRoute: () => workspaceImportAreaRoute,
  path: "/contacts/import/check",
  validateSearch: (search: Record<string, unknown>): { job?: string } => ({
    job: typeof search.job === "string" && search.job !== "" ? search.job : undefined,
  }),
  component: lazyRouteComponent(
    () => import("./components/import_validation/CheckListTab"),
    "CheckListTab",
  ),
});

const workspaceImportStatusRoute = createRoute({
  getParentRoute: () => workspaceImportAreaRoute,
  path: "/contacts/import/status",
  component: lazyRouteComponent(
    () => import("./components/import_validation/ValidationStatusTab"),
    "ValidationStatusTab",
  ),
});

// `?list=<id>` chooses a list on the page: set by the Import button of a list, read once there.
const workspaceImportNewRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/contacts/import/new",
  validateSearch: (search: Record<string, unknown>): { list?: string } => ({
    list: typeof search.list === "string" && search.list !== "" ? search.list : undefined,
  }),
  component: lazyRouteComponent(
    () => import("./components/import_validation/NewImportPage"),
    "NewImportPage",
  ),
});

// One import: the page of a running or finished job. Beside the area's layout, like the start page.
const workspaceImportJobRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/contacts/import/jobs/$jobId",
  component: lazyRouteComponent(
    () => import("./components/import_validation/job/JobPage"),
    "JobPage",
  ),
});

// Create the router
const routeTree = rootRoute.addChildren([
  indexRoute,
  signinRoute,
  logoutRoute,
  setupRoute,
  acceptInvitationRoute,
  workspaceCreateRoute,
  workspaceRoute.addChildren([
    workspaceIndexRoute,
    workspaceBroadcastsRoute,
    workspaceAutomationsRoute,
    workspaceContactsRoute,
    workspaceImportAreaRoute.addChildren([
      workspaceImportsRoute,
      workspaceImportCheckRoute,
      workspaceImportStatusRoute,
    ]),
    workspaceImportNewRoute,
    workspaceImportJobRoute,
    workspaceListsRoute,
    workspaceTransactionalNotificationsRoute,
    workspaceLogsRoute,
    workspaceDeliverabilityRoute,
    workspaceFileManagerRoute,
    workspaceSettingsRedirectRoute,
    workspaceSettingsRoute,
    workspaceTemplatesRoute,
    workspaceAnalyticsRoute,
    workspaceWebAnalyticsRedirectRoute,
    workspaceWebAnalyticsLiveRoute,
    workspaceWebAnalyticsRoute,
    workspaceNewSegmentRoute,
    workspaceBlogRoute,
  ]),
]);

// Create and export the router with explicit type
export const router = createRouter({
  routeTree,
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
