import localFont from "next/font/local";

export const fixedCjk = localFont({
  src: "../assets/fonts/fixed-cjk.woff2",
  weight: "400",
  display: "optional",
  variable: "--font-fixed-cjk",
  adjustFontFallback: false,
});
