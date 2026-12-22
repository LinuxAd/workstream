import "@fontsource-variable/instrument-sans";
import "@fontsource-variable/jetbrains-mono";
import "./styles.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createBrowserRouter, RouterProvider } from "react-router-dom";
import { Layout, NotFound } from "./Layout";
import { StoreProvider } from "./lib/store";
import { BuilderPage } from "./pages/Builder";
import { ComparePage, ComparisonPage } from "./pages/Compare";
import { ImprovePage } from "./pages/Improve";
import { RunPage } from "./pages/Run";
import { RunsPage } from "./pages/Runs";
import { ScoreboardPage } from "./pages/Scoreboard";
import { SettingsPage } from "./pages/Settings";
import { StartPage } from "./pages/Start";
import { WorkflowsPage } from "./pages/Workflows";

const router = createBrowserRouter([
  {
    element: <Layout />,
    children: [
      { path: "/", element: <RunsPage /> },
      { path: "/runs/:id", element: <RunPage /> },
      { path: "/workflows", element: <WorkflowsPage /> },
      { path: "/workflows/new", element: <BuilderPage key="new" /> },
      { path: "/workflows/:source/:name", element: <BuilderPage /> },
      { path: "/start/:source/:name", element: <StartPage /> },
      { path: "/improve", element: <ImprovePage /> },
      { path: "/compare", element: <ComparePage /> },
      { path: "/compare/:group", element: <ComparisonPage /> },
      { path: "/scoreboard", element: <ScoreboardPage /> },
      { path: "/settings", element: <SettingsPage /> },
      { path: "*", element: <NotFound /> },
    ],
  },
]);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <StoreProvider>
      <RouterProvider router={router} />
    </StoreProvider>
  </StrictMode>,
);
