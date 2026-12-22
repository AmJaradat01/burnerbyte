import { describe, expect, it } from "vitest";
import type { DomainAssignment } from "@/types";
import { myDomainLabel } from "./assignments";

function entry(id: string, domain: string, team: string): DomainAssignment {
  return {
    id,
    team_id: `team-${id}`,
    domain_id: `dom-${domain}`,
    domain_name: domain,
    team_name: team,
    access_level: "full",
    settings: {},
    created_at: "2026-01-01T00:00:00Z",
  };
}

describe("myDomainLabel", () => {
  it("shows just the domain when it appears once", () => {
    const all = [entry("1", "a.example.com", "Ops"), entry("2", "b.example.com", "QA")];
    expect(myDomainLabel(all[0], all)).toBe("a.example.com");
  });

  it("adds the team name when a domain is assigned to several of the caller's teams", () => {
    const all = [entry("1", "a.example.com", "Ops"), entry("2", "a.example.com", "QA"), entry("3", "b.example.com", "QA")];
    expect(myDomainLabel(all[0], all)).toBe("a.example.com (Ops)");
    expect(myDomainLabel(all[1], all)).toBe("a.example.com (QA)");
    expect(myDomainLabel(all[2], all)).toBe("b.example.com");
  });

  it("falls back to ids when names are missing", () => {
    const a = { ...entry("1", "a.example.com", "Ops"), team_name: undefined };
    const b = entry("2", "a.example.com", "QA");
    expect(myDomainLabel(a, [a, b])).toBe("a.example.com (team-1)");
  });
});
