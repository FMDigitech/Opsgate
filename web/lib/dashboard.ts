"use client";

import { createContext, useEffect, useState } from "react";
import { api, type DashboardSummary } from "./api";

// The navigation badges and Overview must describe the same server snapshot.
export function useDashboard(path: string | null) {
  const [data, setData] = useState<DashboardSummary>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    if (!path) return;
    let active = true;
    let pending = false;
    async function load() {
      if (pending) return;
      pending = true;
      setLoading(true);
      try {
        const summary = await api<DashboardSummary>("/dashboard");
        if (active) {
          setData(summary);
          setError("");
        }
      } catch (e) {
        if (active) setError(e instanceof Error ? e.message : "Could not load overview");
      } finally {
        pending = false;
        if (active) setLoading(false);
      }
    }
    load();
    const timer = window.setInterval(() => {
      if (!document.hidden) load();
    }, 30000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [path, revision]);

  return { data, loading, error, refresh: () => setRevision((value) => value + 1) };
}

export const DashboardContext = createContext<(ReturnType<typeof useDashboard> & { search: () => void }) | null>(null);
