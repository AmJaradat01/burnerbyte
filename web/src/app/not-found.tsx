import type { Metadata } from "next";
import { NotFoundPage } from "./not-found-page";

export const metadata: Metadata = {
  title: "Page not found",
  robots: { index: false, follow: false },
};

/**
 * Every URL without a page, and every notFound() call, renders this with an
 * HTTP 404 status. The app shell around it chooses the chrome: the app's
 * navigation when signed in, the public header when signed out.
 */
export default function NotFound() {
  return <NotFoundPage />;
}
