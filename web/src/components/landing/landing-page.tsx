"use client";

import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import { ArrowRight, Inbox, Users, Zap, Webhook, KeyRound, Server } from "lucide-react";
import { GithubIcon } from "@/components/github-icon";
import { api, tryGetStatus } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Logo } from "@/components/logo";
import { docsUrl } from "@/lib/docs-url";
import { LiveInboxDemo } from "./live-inbox-demo";

/** Canonical repository, from the go.mod module path (github.com/amjaradat01/burnerbyte). */
const REPO_URL = "https://github.com/AmJaradat01/burnerbyte";
const LICENSE_URL = `${REPO_URL}/blob/main/LICENSE`;

interface SSOStatus {
  enabled: boolean;
  allow_registration: boolean;
  enforce_sso?: boolean;
}

/* The one deliberately dark, art-directed section. The app is light-only,
   so these tokens are set explicitly rather than via a theme class. */
const dark = {
  bg: "bg-[oklch(0.16_0.018_265)]",
  panel: "bg-[oklch(0.128_0.015_265)]",
  border: "border-[oklch(0.30_0.02_265)]",
  text: "text-[oklch(0.96_0.004_75)]",
  body: "text-[oklch(0.80_0.02_265)]",
  dim: "text-[oklch(0.68_0.03_265)]",
  code: "text-[oklch(0.84_0.02_265)]",
  accent: "text-[oklch(0.82_0.12_265)]",
  accentHover: "hover:text-[oklch(0.90_0.10_265)]",
  rule: "bg-[oklch(0.70_0.16_265)]",
  ok: "text-[oklch(0.80_0.13_150)]",
};

function SectionKicker({ children }: { children: string }) {
  return (
    <div className="flex items-center gap-3">
      <span className="h-px w-8 shrink-0 bg-primary/60" />
      <span className="font-mono text-xs uppercase tracking-[0.18em] text-muted-foreground">{children}</span>
    </div>
  );
}

export function LandingPage() {
  const year = new Date().getFullYear();

  const { data: sso } = useQuery({
    queryKey: ["sso-status"],
    queryFn: () => api.get<SSOStatus>("/auth/sso-status"),
    staleTime: 60_000,
  });
  const allowRegistration = sso?.allow_registration ?? true;

  const { data: demoStatus } = useQuery({
    queryKey: ["demo-status"],
    queryFn: tryGetStatus,
    staleTime: 60_000,
  });
  const demoEnabled = demoStatus === true;

  const steps = [
    { num: "01", label: "Create", title: "Generate an address", desc: "Pick a domain, set a lifetime, generate. The inbox is live the instant you create it." },
    { num: "02", label: "Receive", title: "Mail arrives live", desc: "Messages stream in over a WebSocket the moment they land. Nothing to refresh, nothing to poll." },
    { num: "03", label: "Expire", title: "It burns down", desc: "At zero, the inbox and every message in it is gone. No cleanup, no residue, no trace." },
  ];

  const capabilities = [
    { Icon: Inbox, label: "Inboxes", title: "Configurable TTL", desc: "Disposable addresses that auto-expire on the lifetime you choose, from ten minutes to a full day." },
    { Icon: Users, label: "Teams", title: "Six-level RBAC", desc: "Organize domains and inboxes across teams with granular, auditable access control." },
    { Icon: Zap, label: "Real-time", title: "WebSocket delivery", desc: "See email the moment it arrives, with live updates across every open session." },
    { Icon: Webhook, label: "Webhooks", title: "Signed and retried", desc: "HMAC-SHA256 signed delivery with automatic retries and full delivery logs." },
    { Icon: KeyRound, label: "API", title: "Scoped keys", desc: "Programmatic inbox and email management with narrowly scoped API keys." },
    { Icon: Server, label: "Hosting", title: "Yours end to end", desc: "Deploy on your own infrastructure with Docker. No vendor, no lock-in, no third party." },
  ];

  return (
    <div className="min-h-[100dvh] bg-background">
      {/* ── Header ── */}
      <header className="sticky top-0 z-50 border-b border-border bg-background/85 backdrop-blur-md supports-[backdrop-filter]:bg-background/70">
        <div className="mx-auto flex h-14 max-w-6xl items-center justify-between px-6 sm:px-8">
          <Link href="/" aria-label="BurnerByte home">
            <Logo />
          </Link>
          <nav className="flex items-center gap-0.5 text-sm sm:gap-1">
            <a
              href={docsUrl()}
              target="_blank"
              rel="noreferrer"
              className="rounded-md px-3 py-2 text-muted-foreground transition-colors duration-150 hover:text-foreground"
            >
              Docs
            </a>
            <a
              href={REPO_URL}
              target="_blank"
              rel="noreferrer"
              className="hidden items-center gap-1.5 rounded-md px-3 py-2 text-muted-foreground transition-colors duration-150 hover:text-foreground sm:inline-flex"
            >
              <GithubIcon className="h-4 w-4" />
              GitHub
            </a>
            <Link href="/login" className="rounded-md px-3 py-2 font-medium transition-colors duration-150 hover:bg-muted">
              Sign in
            </Link>
            {allowRegistration && (
              <Link
                href="/register"
                className="ml-1 inline-flex items-center rounded-md bg-primary px-3.5 py-2 font-medium text-primary-foreground transition-colors duration-150 hover:bg-primary/90"
              >
                Get started
              </Link>
            )}
          </nav>
        </div>
      </header>

      <div className="relative isolate overflow-hidden">
        <div aria-hidden className="pointer-events-none absolute inset-x-0 top-0 -z-10 h-[480px] grid-texture" />

        {/* ── Datasheet masthead ── */}
        <div className="border-b border-border">
          <div className="mx-auto flex max-w-6xl items-center justify-between gap-4 px-6 py-2.5 font-mono text-[11px] uppercase tracking-[0.14em] text-muted-foreground sm:px-8">
            <span className="truncate">Self-hosted mail infrastructure</span>
            <span className="shrink-0 text-foreground/70">Source-available</span>
          </div>
        </div>

        {/* ── Hero ── */}
        <section className="mx-auto max-w-6xl px-6 sm:px-8">
          <div className="grid items-center gap-12 py-20 sm:py-24 lg:grid-cols-12 lg:gap-14 lg:py-28">
            <div className="lg:col-span-7">
              <h1 className="anim-rise text-display">
                <span className="block">Disposable email,</span>
                <span className="block text-primary">on infrastructure you own.</span>
              </h1>
              <p
                className="anim-rise mt-7 max-w-lg text-pretty text-[1.05rem] leading-relaxed text-muted-foreground"
                style={{ animationDelay: "70ms" }}
              >
                Self-hosted temporary inboxes for technical teams. Spin one up in seconds, watch mail arrive in real time, and let it expire on a timer you set. Your data never leaves your servers.
              </p>
              <div className="anim-rise mt-10 flex flex-wrap items-center gap-3" style={{ animationDelay: "140ms" }}>
                <Link
                  href={allowRegistration ? "/register" : "/login"}
                  className="group inline-flex h-12 items-center gap-2 rounded-lg bg-primary px-7 text-sm font-semibold text-primary-foreground shadow-sm transition-all duration-150 hover:bg-primary/85 hover:shadow-md active:translate-y-px"
                >
                  {allowRegistration ? "Get started" : "Sign in"}
                  <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
                </Link>
                {demoEnabled ? (
                  <Link
                    href="/try"
                    className="inline-flex h-12 items-center rounded-lg border border-border bg-background px-7 text-sm font-medium transition-all duration-150 hover:bg-muted hover:border-border/80 active:translate-y-px"
                  >
                    Try it live
                  </Link>
                ) : (
                  <a
                    href={docsUrl()}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex h-12 items-center rounded-lg border border-border bg-background px-7 text-sm font-medium transition-all duration-150 hover:bg-muted hover:border-border/80 active:translate-y-px"
                  >
                    Read the docs
                  </a>
                )}
              </div>
              <ul
                className="anim-rise mt-9 flex flex-wrap items-center gap-x-4 gap-y-2 font-mono text-[11px] uppercase tracking-[0.12em] text-muted-foreground"
                style={{ animationDelay: "210ms" }}
              >
                {["RBAC with custom roles", "Real-time WebSocket", "HMAC webhooks", "Docker"].map((item, i) => (
                  <li key={item} className="flex items-center gap-4">
                    {i > 0 && <span className="h-3.5 w-px bg-border" aria-hidden="true" />}
                    <span>{item}</span>
                  </li>
                ))}
              </ul>
            </div>

            <div className="anim-rise lg:col-span-5" style={{ animationDelay: "120ms" }}>
              <div className="relative">
                {/* Decorative gradient backdrop - stronger presence */}
                <div
                  aria-hidden="true"
                  className="absolute -inset-6 -z-10 rounded-3xl"
                  style={{
                    background: "radial-gradient(ellipse 90% 80% at 55% 40%, color-mix(in oklch, var(--primary) 12%, transparent), transparent 70%)",
                  }}
                />
                <LiveInboxDemo
                  labels={{
                    inboxLabel: "Inbox",
                    expiresIn: "expires in",
                    expired: "Inbox expired",
                  }}
                />
              </div>
            </div>
          </div>
        </section>
      </div>

      {/* ── 01 Lifecycle ── */}
      <section className="border-t border-border">
        <div className="mx-auto max-w-6xl px-6 py-16 sm:px-8 sm:py-20">
          <SectionKicker>Lifecycle</SectionKicker>
          <h2 className="mt-4 max-w-2xl text-balance text-3xl font-semibold tracking-tight sm:text-4xl">
            Three seconds to a working inbox.
          </h2>
          <div className="reveal mt-12 grid gap-6 sm:grid-cols-3">
            {steps.map((step, i) => (
              <div key={step.num} className={`relative group ${i === 0 ? "reveal-d1" : i === 1 ? "reveal-d2" : "reveal-d3"}`}>
                {/* Connector line between steps (hidden on mobile and for last item) */}
                {i < steps.length - 1 && (
                  <div aria-hidden="true" className="absolute top-8 -right-3 hidden h-px w-6 bg-border sm:block" />
                )}
                <div className="h-full rounded-xl border bg-background p-6 transition-colors duration-200 hover:bg-muted/40 sm:p-8">
                  <div className="flex h-10 w-10 items-center justify-center rounded-lg bg-primary/10 font-mono text-sm font-bold text-primary tabular-nums">
                    {step.num}
                  </div>
                  <div className="mt-5 font-mono text-[11px] uppercase tracking-[0.14em] text-muted-foreground">
                    {step.label}
                  </div>
                  <h3 className="mt-2 text-lg font-semibold">{step.title}</h3>
                  <p className="mt-2 text-sm leading-relaxed text-muted-foreground">{step.desc}</p>
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* ── 02 Capabilities ── */}
      <section className="border-t border-border bg-muted/20">
        <div className="mx-auto max-w-6xl px-6 py-16 sm:px-8 sm:py-20">
          <SectionKicker>Capabilities</SectionKicker>
          <div className="mt-4 flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
            <h2 className="max-w-xl text-balance text-3xl font-semibold tracking-tight sm:text-4xl">
              Built like infrastructure, not a toy.
            </h2>
            <p className="max-w-sm text-sm leading-relaxed text-muted-foreground">Everything a security-conscious team needs to run disposable mail in production.</p>
          </div>

          {/* Primary capabilities - larger, visual grid */}
          <div className="reveal mt-12 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {capabilities.slice(0, 3).map((cap) => (
              <div
                key={cap.label}
                className="group h-full rounded-xl border bg-background p-6 transition-all duration-200 hover:shadow-sm hover:border-primary/20"
              >
                <div className="flex h-10 w-10 items-center justify-center rounded-lg bg-muted transition-colors duration-200 group-hover:bg-primary/10">
                  <cap.Icon
                    className="h-5 w-5 text-muted-foreground transition-colors duration-200 group-hover:text-primary"
                    aria-hidden="true"
                  />
                </div>
                <h3 className="mt-4 font-semibold">{cap.title}</h3>
                <p className="mt-1.5 text-sm leading-relaxed text-muted-foreground">{cap.desc}</p>
              </div>
            ))}
          </div>

          {/* Secondary capabilities - compact horizontal list */}
          <div className="reveal mt-4 grid gap-4 sm:grid-cols-3">
            {capabilities.slice(3).map((cap) => (
              <div
                key={cap.label}
                className="group flex h-full items-start gap-3 rounded-lg border bg-background px-4 py-4 transition-colors duration-200 hover:bg-muted/40"
              >
                <cap.Icon
                  className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground transition-colors duration-200 group-hover:text-primary"
                  aria-hidden="true"
                />
                <div className="min-w-0">
                  <h3 className="text-sm font-semibold">{cap.title}</h3>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">{cap.desc}</p>
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* ── 03 Ownership (dark climax) ── */}
      <section className={cn("border-t border-border", dark.bg, dark.text)}>
        <div className="mx-auto max-w-6xl px-6 py-20 sm:px-8 sm:py-28">
          <div className="reveal-up grid gap-12 lg:grid-cols-2 lg:items-center lg:gap-16">
            <div>
              <div className="flex items-center gap-3">
                <span className={cn("h-px w-8 shrink-0", dark.rule)} />
                <span className={cn("font-mono text-xs uppercase tracking-[0.18em]", dark.dim)}>Ownership</span>
              </div>
              <h2 className="mt-4 text-balance text-3xl font-semibold tracking-tight sm:text-4xl lg:text-[2.75rem] lg:leading-[1.08]">
                Your servers. Your data. No exceptions.
              </h2>
              <p className={cn("mt-5 max-w-lg text-pretty leading-relaxed", dark.body)}>BurnerByte runs entirely on infrastructure you control. No inbox contents, no addresses, and no metadata ever reach a third party. Every administrative action is written to an audit trail your security team can defend.</p>
              <p className={cn("mt-8 font-mono text-xs", dark.dim)}>Source-available · Self-hosted · No telemetry · Your domains</p>
              <a
                href={docsUrl("self-hosting/production")}
                target="_blank"
                rel="noreferrer"
                className={cn("group mt-8 inline-flex items-center gap-2 text-sm font-medium transition-colors duration-150", dark.accent, dark.accentHover)}
              >
                Read the self-hosting guide
                <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
              </a>
            </div>

            <div className={cn("overflow-hidden rounded-xl border", dark.border, dark.panel)}>
              <div className={cn("border-b px-4 py-2.5", dark.border)}>
                <span className={cn("font-mono text-[11px]", dark.dim)}>burnerbyte / deploy</span>
              </div>
              <pre className={cn("overflow-x-auto px-4 py-4 font-mono text-[13px] leading-relaxed", dark.code)}>
                <code>
                  <span className={dark.dim}>$</span> docker compose up -d{"\n"}
                  <span className={dark.ok}>{"✓"}</span> smtpd{"   "}
                  <span className={dark.dim}>listening on :25</span>{"\n"}
                  <span className={dark.ok}>{"✓"}</span> api{"     "}
                  <span className={dark.dim}>listening on :8080</span>{"\n"}
                  <span className={dark.ok}>{"✓"}</span> web{"     "}
                  <span className={dark.dim}>ready at http://localhost:3000</span>{"\n\n"}
                  <span className={dark.body}>Your inbox platform is live.</span>{" "}
                  <span className={cn("cursor-blink", dark.accent)} aria-hidden="true">
                    {"▋"}
                  </span>
                </code>
              </pre>
            </div>
          </div>
        </div>
      </section>

      {/* ── Final CTA ── */}
      <section className="relative isolate border-t border-border">
        <div aria-hidden className="cta-veil pointer-events-none absolute inset-0 -z-10" />
        <div className="reveal-up mx-auto max-w-6xl px-6 py-24 sm:px-8 sm:py-32">
          <div className="mx-auto max-w-lg text-center">
            <h2 className="text-headline">Run your first inbox today.</h2>
            <p className="mx-auto mt-4 max-w-md text-muted-foreground">Deploy with Docker, point a domain, invite your team.</p>
            <div className="mt-10 flex flex-col items-center gap-3 sm:flex-row sm:justify-center">
              <Link
                href={allowRegistration ? "/register" : "/login"}
                className="group inline-flex h-12 items-center gap-2 rounded-lg bg-primary px-7 text-sm font-semibold text-primary-foreground shadow-sm transition-all duration-150 hover:bg-primary/85 hover:shadow-md active:translate-y-px"
              >
                {allowRegistration ? "Get started" : "Sign in"}
                <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
              </Link>
              <a
                href={docsUrl("self-hosting/production")}
                target="_blank"
                rel="noreferrer"
                className="inline-flex h-12 items-center rounded-lg border border-border bg-background px-7 text-sm font-medium transition-all duration-150 hover:bg-muted hover:border-border/80 active:translate-y-px"
              >
                Read the self-hosting guide
              </a>
            </div>
          </div>
        </div>
      </section>

      {/* ── Footer ── */}
      <footer className="border-t border-border bg-muted/20">
        <div className="mx-auto max-w-6xl px-6 py-12 sm:px-8">
          <div className="grid gap-10 sm:grid-cols-2 lg:grid-cols-[1.6fr_1fr_1fr_1fr]">
            <div>
              <Logo />
              <p className="mt-3 max-w-xs text-sm text-muted-foreground">Self-hosted temporary email for technical teams.</p>
            </div>
            <FooterCol label="Product">
              <FooterLink href="/login">Sign in</FooterLink>
              {allowRegistration && <FooterLink href="/register">Get started</FooterLink>}
            </FooterCol>
            <FooterCol label="Resources">
              <FooterLink href={docsUrl()} external>
                Documentation
              </FooterLink>
              <FooterLink href={docsUrl("api")} external>
                API reference
              </FooterLink>
              <FooterLink href={docsUrl("self-hosting/production")} external>
                Self-hosting
              </FooterLink>
            </FooterCol>
            <FooterCol label="Project">
              <FooterLink href={REPO_URL} external>
                GitHub
              </FooterLink>
              <FooterLink href={LICENSE_URL} external>
                License
              </FooterLink>
            </FooterCol>
          </div>
          <div className="mt-10 flex flex-col gap-2 border-t border-border pt-6 text-xs text-muted-foreground sm:flex-row sm:items-center sm:justify-between">
            <p>
              {"©"} {year} BurnerByte. Source-available, self-hosted temporary email platform.
            </p>
            <p className="font-mono">Elastic License 2.0.</p>
          </div>
        </div>
      </footer>
    </div>
  );
}

function FooterCol({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <div className="font-mono text-[11px] uppercase tracking-[0.14em] text-muted-foreground">{label}</div>
      <ul className="mt-4 space-y-2.5 text-sm">{children}</ul>
    </div>
  );
}

function FooterLink({ href, external, children }: { href: string; external?: boolean; children: React.ReactNode }) {
  if (external) {
    return (
      <li>
        <a href={href} target="_blank" rel="noreferrer" className="text-muted-foreground transition-colors duration-150 hover:text-foreground">
          {children}
        </a>
      </li>
    );
  }
  return (
    <li>
      <Link href={href} className="text-muted-foreground transition-colors duration-150 hover:text-foreground">
        {children}
      </Link>
    </li>
  );
}
