import { create } from "zustand";
import { persist, type PersistStorage } from "zustand/middleware";

interface UIState {
  /**
   * Keys of expanded session groups. `null` means the user has not toggled
   * anything yet, so the caller derives a default (newest group open).
   */
  expanded: string[] | null;
  /** Flips one group. `current` is the effective set the user is looking at. */
  toggleGroup: (key: string, current: string[]) => void;
}

type Persisted = Pick<UIState, "expanded">;

/**
 * Stores the bare JSON array under the key the app used before zustand, so
 * existing users keep their state. Every storage access is guarded: it can
 * throw when storage is blocked, and the store then works in memory only.
 */
const storage: PersistStorage<Persisted> = {
  getItem: (name) => {
    try {
      const raw = localStorage.getItem(name);
      if (raw === null) return null;
      const v: unknown = JSON.parse(raw);
      if (!Array.isArray(v)) return null;
      return {
        state: {
          expanded: v.filter((x): x is string => typeof x === "string"),
        },
      };
    } catch {
      return null;
    }
  },
  setItem: (name, value) => {
    try {
      if (value.state.expanded === null) localStorage.removeItem(name);
      else localStorage.setItem(name, JSON.stringify(value.state.expanded));
    } catch {
      // storage unavailable: state still works for this visit
    }
  },
  removeItem: (name) => {
    try {
      localStorage.removeItem(name);
    } catch {
      // ignore
    }
  },
};

export const useUIStore = create<UIState>()(
  persist(
    (set) => ({
      expanded: null,
      toggleGroup: (key, current) =>
        set({
          expanded: current.includes(key)
            ? current.filter((k) => k !== key)
            : [...current, key],
        }),
    }),
    {
      name: "pr.expandedSessions",
      storage,
      partialize: (s) => ({ expanded: s.expanded }),
    },
  ),
);
