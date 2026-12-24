import { Outlet } from "@tanstack/react-router";

/**
 * The pages outside a workspace: an invitation, a claim, a device, the first
 * steps. They name people, projects and addresses, so all of a page is marked
 * as content, which a session recording masks.
 */
export function AuthLayout() {
  return (
    <div data-sensitive="" className="relative z-10">
      <Outlet />
    </div>
  );
}
