import { useEffect } from "react";
import { ErrorBoundary } from "./features/app/chrome";
import { AppShell } from "./features/app/AppShell";
import { installRepoWikiBridge } from "./lib/repowiki";

export default function App() {
  // Repo Wiki evidence jumps are process-wide shell events, so the listener
  // must live at the root: the Wiki tab itself unmounts when Files takes focus.
  useEffect(() => installRepoWikiBridge(), []);
  return (
    <ErrorBoundary>
      <AppShell />
    </ErrorBoundary>
  );
}
