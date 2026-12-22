import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { SecretUnavailableNotice } from "./secret-unavailable-notice";

describe("SecretUnavailableNotice", () => {
  it("renders nothing while the secret is readable", () => {
    const { container } = render(<SecretUnavailableNotice webhook={{ active: true }} rotateAction={<button>Rotate secret</button>} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("explains the state and offers the rotation", () => {
    render(<SecretUnavailableNotice webhook={{ active: true, secret_unavailable: true }} rotateAction={<button>Rotate secret</button>} />);
    expect(screen.getByRole("status")).toHaveTextContent("The signing secret cannot be read on this server.");
    expect(screen.getByRole("status")).toHaveTextContent("Deliveries are skipped.");
    expect(screen.getByRole("status")).toHaveTextContent("ENCRYPTION_KEY");
    expect(screen.getByRole("button", { name: "Rotate secret" })).toBeInTheDocument();
  });

  it("says a disabled webhook cannot be turned on until it is fixed", () => {
    render(<SecretUnavailableNotice webhook={{ active: false, secret_unavailable: true }} />);
    expect(screen.getByRole("status")).toHaveTextContent("cannot be turned on until this is fixed");
    // Without the manage permission there is no call to action.
    expect(screen.queryByRole("button")).toBeNull();
  });
});
