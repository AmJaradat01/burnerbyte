import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { ConnectionTestResultView } from "@/components/setup/connection-test-result";

describe("ConnectionTestResultView", () => {
  it("shows success with the response time", () => {
    render(<ConnectionTestResultView result={{ success: true, message: "ok", response_time: "12ms" }} />);
    expect(screen.getByText("Connection successful")).toBeInTheDocument();
    expect(screen.getByText("ok (12ms)")).toBeInTheDocument();
  });

  it("shows a refused private address as not tested, not failed", () => {
    render(<ConnectionTestResultView result={{ success: false, notTested: true, message: "private", response_time: "" }} />);
    expect(screen.getByText("Not tested here")).toBeInTheDocument();
    expect(screen.queryByText("Connection failed")).not.toBeInTheDocument();
  });

  it("shows a failure", () => {
    render(<ConnectionTestResultView result={{ success: false, message: "refused", response_time: "" }} />);
    expect(screen.getByText("Connection failed")).toBeInTheDocument();
  });
});
