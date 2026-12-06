"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import styles from "@/components/layout/FeedbackNotice.module.css";

export type ToastType = "success" | "error" | "info" | "warning";

interface Toast {
  id: number;
  message: string;
  type: ToastType;
  expiresAt: number;
}

interface ToastContextValue {
  toasts: Toast[];
  removeToast: (id: number) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);
let showGlobalToast: ((message: string, type: ToastType) => void) | null = null;

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(0);

  const showToast = useCallback((message: string, type: ToastType) => {
    const entry = { id: ++nextId.current, message, type, expiresAt: Date.now() + 5000 };
    setToasts((current) => [...current, entry]);
  }, []);

  const removeToast = useCallback((id: number) => {
    setToasts((current) => current.filter((entry) => entry.id !== id));
  }, []);

  useEffect(() => {
    showGlobalToast = showToast;
    return () => {
      if (showGlobalToast === showToast) showGlobalToast = null;
    };
  }, [showToast]);

  useEffect(() => {
    if (!toasts.length) return;
    const expiresAt = Math.min(...toasts.map((entry) => entry.expiresAt));
    const timer = window.setTimeout(() => {
      const now = Date.now();
      setToasts((current) => current.filter((entry) => entry.expiresAt > now));
    }, Math.max(0, expiresAt - Date.now()));
    return () => window.clearTimeout(timer);
  }, [toasts]);

  const value = useMemo(() => ({ toasts, removeToast }), [toasts, removeToast]);
  return <ToastContext.Provider value={value}>{children}</ToastContext.Provider>;
}

export function ToastNotices() {
  const context = useContext(ToastContext);
  if (!context?.toasts.length) return null;

  return (
    <aside className={styles.notice} aria-label="操作提示">
      <ul className={styles.list}>
        {context.toasts.map(({ id, message, type }) => (
          <li className={styles.row} key={id}>
            <span
              role={type === "error" ? "alert" : "status"}
              className={styles.message}
              data-tone={type}
            >
              {message}
            </span>
            <button
              type="button"
              className={styles.action}
              onClick={() => context.removeToast(id)}
              aria-label={`关闭提示：${message}`}
            >
              关闭
            </button>
          </li>
        ))}
      </ul>
    </aside>
  );
}

function publishToast(message: string, type: ToastType) {
  if (showGlobalToast) {
    showGlobalToast(message, type);
  } else {
    console.warn("[Toast] ToastProvider not found, message:", message);
  }
}

export const toast = {
  success: (message: string) => publishToast(message, "success"),
  error: (message: string) => publishToast(message, "error"),
  info: (message: string) => publishToast(message, "info"),
  warning: (message: string) => publishToast(message, "warning"),
};
