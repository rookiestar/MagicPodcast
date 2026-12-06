import type { Metadata, Viewport } from "next";
import localFont from "next/font/local";
import "lxgw-wenkai-screen-webfont/lxgwwenkaigbscreen.css";
import "@fontsource-variable/newsreader/wght.css";
import "@fontsource-variable/ibm-plex-sans/wght.css";
import "@fontsource/ibm-plex-mono/latin-500.css";
import "@fontsource/ibm-plex-mono/latin-600.css";
import "./globals.css";
import DeferredEditorialAssets from "@/components/layout/DeferredEditorialAssets";
import { CompletionUndoProvider } from "@/components/inbox/CompletionUndoProvider";
import { ToastNotices, ToastProvider } from "@/lib/toast";
import { SearchProvider } from "@/contexts/SearchContext";

const fixedLatin = localFont({
  src: "../assets/fonts/fixed-latin.woff2",
  weight: "650",
  display: "optional",
  variable: "--font-fixed-latin",
  adjustFontFallback: false,
});

export const metadata: Metadata = {
  title: "MagicPodcast - 个人播客知识库",
  description: "个人播客管理与自动化处理工具",
  icons: {
    icon: {
      url: "/brand/magicpodcast-tuning-mark.png",
      type: "image/png",
      sizes: "256x256",
    },
    apple: "/brand/magicpodcast-tuning-mark.png",
  },
};

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  maximumScale: 5,
  viewportFit: "cover",
};

export default function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    <html lang="zh-CN" className={fixedLatin.variable}>
      <body>
        <noscript>
          <style>{"[data-editorial-title-pending], [data-editorial-html-headings='pending'] :is(h1,h2,h3,h4,h5,h6) { visibility: visible; }"}</style>
        </noscript>
        <DeferredEditorialAssets />
        <SearchProvider>
          <ToastProvider>
            <CompletionUndoProvider additionalNotices={<ToastNotices />}>
              {children}
            </CompletionUndoProvider>
          </ToastProvider>
        </SearchProvider>
      </body>
    </html>
  );
}
