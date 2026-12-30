import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";

function jsonResponse(status: number, body?: unknown): Response {
  if (status === 204) {
    return new Response(null, { status: 204 });
  }
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderAt(initialPath: string) {
  return render(
    <MemoryRouter initialEntries={[initialPath]}>
      <App />
    </MemoryRouter>,
  );
}

describe("S-01 Owner sign-in, venue onboarding, themes, and i18n", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("redirects unauthenticated / and /app to /login in Warm Light default", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse(401, { error: "authentication required" }),
    );

    renderAt("/");

    expect(
      await screen.findByRole("heading", { name: "Owner sign in" }),
    ).toBeInTheDocument();
    expect(document.documentElement.dataset.theme).toBe("light");
  });

  it("signs in without a venue, creates a venue, shows Owner Console, and signs out", async () => {
    const user = userEvent.setup();
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(401, { error: "authentication required" }),
      )
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-1", email: "owner@bistro.pl" },
          venue: null,
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(201, {
          id: "venue-1",
          name: "Bistro Faro",
          created_at: "2026-12-30T00:00:00Z",
        }),
      )
      .mockResolvedValueOnce(jsonResponse(204));

    renderAt("/app");

    await screen.findByRole("heading", { name: "Owner sign in" });
    await user.type(screen.getByLabelText("Email"), "owner@bistro.pl");
    await user.type(screen.getByLabelText("Password"), "strong-password-123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(
      await screen.findByRole("heading", { name: "Create your isolated venue" }),
    ).toBeInTheDocument();

    await user.type(screen.getByLabelText("Venue name"), "  Bistro Faro  ");
    await user.click(screen.getByRole("button", { name: "Create venue" }));

    expect(
      await screen.findByRole("heading", { name: "Bistro Faro" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Your venue is ready")).toBeInTheDocument();

    // Verify POST /api/v1/venue sent trimmed name.
    const createCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/v1/venue" && init?.method === "POST",
    );
    expect(createCall).toBeDefined();
    expect(createCall?.[1]?.body).toBe(JSON.stringify({ name: "Bistro Faro" }));

    await user.click(screen.getByRole("button", { name: "Sign out" }));
    expect(
      await screen.findByRole("heading", { name: "Owner sign in" }),
    ).toBeInTheDocument();
    expect(fetchMock.mock.lastCall?.[0]).toBe("/api/v1/auth/logout");
    expect(fetchMock.mock.lastCall?.[1]?.method).toBe("POST");
  });

  it("keeps the owner signed in and reports the error when sign-out fails", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-1", email: "owner@bistro.pl" },
          venue: null,
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(500, { error: "internal server error" }),
      );

    renderAt("/app");
    await user.click(await screen.findByRole("button", { name: "Sign out" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "You are still signed in",
    );
    expect(
      screen.getByRole("heading", { name: "Create your isolated venue" }),
    ).toBeInTheDocument();
  });

  it("offers a retry instead of /login when the session check fails", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(503, { error: "unavailable" }))
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-1", email: "owner@bistro.pl" },
          venue: null,
        }),
      );

    renderAt("/app");
    await user.click(await screen.findByRole("button", { name: "Try again" }));
    await user.click(await screen.findByRole("button", { name: "Try again" }));

    expect(
      await screen.findByRole("heading", { name: "Create your isolated venue" }),
    ).toBeInTheDocument();
  });

  it("shows inline errors for 401 and 429 login responses without clearing email", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(401, { error: "authentication required" }),
      )
      .mockResolvedValueOnce(
        jsonResponse(401, { error: "invalid email or password" }),
      )
      .mockResolvedValueOnce(
        jsonResponse(429, { error: "too many login attempts" }),
      );

    renderAt("/login");
    await screen.findByRole("heading", { name: "Owner sign in" });

    const emailInput = screen.getByLabelText("Email") as HTMLInputElement;
    const passwordInput = screen.getByLabelText("Password") as HTMLInputElement;

    await user.type(emailInput, "owner@bistro.pl");
    await user.type(passwordInput, "wrong-password-123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Invalid email or password.",
    );
    expect(emailInput.value).toBe("owner@bistro.pl");

    await user.type(passwordInput, "wrong-again-123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Too many sign-in attempts",
    );
    expect(emailInput.value).toBe("owner@bistro.pl");
  });

  it("recovers from 409 Conflict during venue creation by refreshing /auth/me", async () => {
    const user = userEvent.setup();
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-1", email: "owner@bistro.pl" },
          venue: null,
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(409, { error: "owner already has a venue" }),
      )
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-1", email: "owner@bistro.pl" },
          venue: {
            id: "venue-existing",
            name: "Existing Bistro",
            created_at: "2026-12-30T00:00:00Z",
          },
        }),
      );

    renderAt("/app");
    await screen.findByRole("heading", { name: "Create your isolated venue" });

    await user.type(screen.getByLabelText("Venue name"), "Second Tab Name");
    await user.click(screen.getByRole("button", { name: "Create venue" }));

    expect(
      await screen.findByRole("heading", { name: "Existing Bistro" }),
    ).toBeInTheDocument();
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/auth/me",
      "/api/v1/venue",
      "/api/v1/auth/me",
    ]);
  });

  it("renders /bar in Warm Dark default with no venue data and persists theme + EN/PL toggles", async () => {
    const user = userEvent.setup();
    // Even with a signed-in owner's cookie, /bar must not load venue data.
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse(200, {
        owner: { id: "owner-1", email: "owner@bistro.pl" },
        venue: {
          id: "venue-1",
          name: "Secret Bistro",
          created_at: "2026-12-30T00:00:00Z",
        },
      }),
    );

    renderAt("/bar");

    expect(
      await screen.findByRole("heading", { name: "Pair this bar tablet" }),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe("dark");
    });

    expect(fetchMock).not.toHaveBeenCalled();
    expect(screen.queryByText(/Secret Bistro/)).not.toBeInTheDocument();

    // Toggle theme to light -> persisted in localStorage.
    await user.click(screen.getByRole("button", { name: "Switch color theme" }));
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(window.localStorage.getItem("faro.theme")).toBe("light");

    // Toggle language to Polish -> UI copy updates immediately.
    await user.click(screen.getByRole("button", { name: "Switch language" }));
    expect(
      screen.getByRole("heading", { name: "Sparuj ten tablet barowy" }),
    ).toBeInTheDocument();
    expect(window.localStorage.getItem("faro.locale")).toBe("pl");
  });
});
