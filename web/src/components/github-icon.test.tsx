import { describe, it, expect } from "vitest";
import { render } from "@testing-library/react";
import { ArrowRight } from "lucide-react";
import { GithubIcon } from "./github-icon";

describe("GithubIcon", () => {
  it("draws like the Lucide icons beside it and stays decorative", () => {
    const { container } = render(<GithubIcon className="h-4 w-4" />);
    const svg = container.querySelector("svg")!;
    const lucide = render(<ArrowRight />).container.querySelector("svg")!;
    for (const attr of ["viewBox", "fill", "stroke", "stroke-width", "stroke-linecap", "stroke-linejoin"]) {
      expect(svg.getAttribute(attr), attr).toBe(lucide.getAttribute(attr));
    }
    expect(svg).toHaveAttribute("aria-hidden", "true");
    expect(svg).toHaveClass("h-4", "w-4");
    expect(svg.querySelectorAll("path")).toHaveLength(2);
  });
});
