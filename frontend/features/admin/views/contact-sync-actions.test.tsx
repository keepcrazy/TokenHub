import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ContactSyncActions } from "./contact-sync-actions";

afterEach(cleanup);

describe("contact sync action dropdown", () => {
  it("closes before invoking an action so dialog focus is not stolen", () => {
    let closedOnAction = false;
    render(<ContactSyncActions name="Synthetic employee"><button onClick={() => {
      closedOnAction = !screen.getByText("更多操作").closest("details")!.open;
    }}>Action</button></ContactSyncActions>);
    const trigger = screen.getByText("更多操作");
    const details = trigger.closest("details")!;
    details.open = true;
    fireEvent.click(screen.getByText("Action"));
    expect(closedOnAction).toBe(true);
    expect(document.activeElement).toBe(trigger);
  });

  it("closes with Escape and restores focus to its labeled trigger", () => {
    render(<ContactSyncActions name="Synthetic employee"><button>Action</button></ContactSyncActions>);
    const trigger = screen.getByLabelText("更多操作：Synthetic employee");
    const details = trigger.closest("details")!;
    details.open = true;
    fireEvent.keyDown(screen.getByText("Action"), { key: "Escape" });
    expect(details.open).toBe(false);
    expect(document.activeElement).toBe(trigger);
  });
});
