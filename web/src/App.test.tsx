import { act, render, screen, waitFor, within } from "@testing-library/react";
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
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }))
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
    expect(
      await screen.findByRole("heading", { name: "Paired lamps" }),
    ).toBeInTheDocument();
    expect(await screen.findByText("No lamps paired yet")).toBeInTheDocument();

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
      )
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }));

    renderAt("/app");
    await screen.findByRole("heading", { name: "Create your isolated venue" });

    await user.type(screen.getByLabelText("Venue name"), "Second Tab Name");
    await user.click(screen.getByRole("button", { name: "Create venue" }));

    expect(
      await screen.findByRole("heading", { name: "Existing Bistro" }),
    ).toBeInTheDocument();
    await screen.findByText("No lamps paired yet");
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/auth/me",
      "/api/v1/venue",
      "/api/v1/auth/me",
      "/api/v1/lamps",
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

describe("S-02 Lamp list, pairing dialog, and /pair#CODE link flow", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  const ownerWithVenue = {
    owner: { id: "owner-1", email: "owner@bistro.pl" },
    venue: {
      id: "venue-1",
      name: "Bistro Faro",
      created_at: "2026-12-30T00:00:00Z",
    },
  };

  it("sorts lamps naturally (Bar, Stolik 2, Stolik 10), handles load error retry, and highlights newly paired lamp", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(503, { error: "db asleep" }))
      .mockResolvedValueOnce(
        jsonResponse(200, {
          lamps: [
            {
              id: "lamp-10",
              name: "Stolik 10",
              description: "Przy oknie",
              pairing_code: "7K3M-Q9TA",
              paired_at: "2026-12-30T10:00:00Z",
            },
            {
              id: "lamp-bar",
              name: "Bar",
              description: "",
              pairing_code: "7K3M-Q9TB",
              paired_at: "2026-12-30T10:01:00Z",
            },
          ],
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(201, {
          id: "lamp-2",
          name: "Stolik 2",
          description: "Ogródek",
          pairing_code: "7K3M-Q9TC",
          paired_at: "2026-12-30T10:02:00Z",
        }),
      );

    renderAt("/app");

    // Load error with retry recovers.
    expect(
      await screen.findByText(/Could not load your lamps/),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Try again" }));

    const list = await screen.findByRole("list");
    expect(
      within(list)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual([
      expect.stringContaining("Bar"),
      expect.stringContaining("Stolik 10"),
    ]);

    // Pair Stolik 2 via pasted link -> inserted in natural middle position and highlighted.
    await user.click(screen.getByRole("button", { name: "Pair lamp" }));
    const dialog = screen.getByRole("dialog");
    await user.type(
      within(dialog).getByLabelText("Pairing code or link"),
      "https://future-domain.example/pair#7k3mq9tc",
    );
    await user.type(within(dialog).getByLabelText("Table name"), "Stolik 2");
    await user.type(
      within(dialog).getByLabelText("Description (optional)"),
      "Ogródek",
    );
    await user.click(within(dialog).getByRole("button", { name: "Pair lamp" }));

    await waitFor(() => {
      expect(dialog).not.toHaveAttribute("open");
    });

    const items = within(screen.getByRole("list")).getAllByRole("listitem");
    expect(items.map((li) => li.textContent)).toEqual([
      expect.stringContaining("Bar"),
      expect.stringContaining("Stolik 2"),
      expect.stringContaining("Stolik 10"),
    ]);
    expect(items[1]).toHaveAttribute("data-highlighted", "true");
    expect(items[1]).toHaveTextContent("7K3M-Q9TC");
    expect(items[1]).toHaveTextContent("Just paired");
  });

  it("opens prefilled dialog when visiting /pair#CODE while signed in", async () => {
    const user = userEvent.setup();
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }))
      .mockResolvedValueOnce(
        jsonResponse(201, {
          id: "lamp-1",
          name: "Stolik 5",
          description: "",
          pairing_code: "7K3M-Q9TX",
          paired_at: "2026-12-30T10:00:00Z",
        }),
      );

    renderAt("/pair#7k3mq9tx");

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveAttribute("open");
    expect(
      (within(dialog).getByLabelText("Pairing code or link") as HTMLInputElement)
        .value,
    ).toBe("7K3M-Q9TX");

    await user.type(within(dialog).getByLabelText("Table name"), "Stolik 5");
    await user.click(within(dialog).getByRole("button", { name: "Pair lamp" }));

    expect(await screen.findByText("Stolik 5")).toBeInTheDocument();
    const pairCall = fetchMock.mock.calls.find(
      ([url]) => url === "/api/v1/lamps/pair",
    );
    expect(pairCall?.[1]?.body).toBe(
      JSON.stringify({
        pairing_code: "7K3M-Q9TX",
        name: "Stolik 5",
        description: "",
      }),
    );
  });

  it("preserves /pair#CODE across sign-in and first-time venue creation", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(401, { error: "authentication required" }),
      )
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-new", email: "new@bistro.pl" },
          venue: null,
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(201, {
          id: "venue-new",
          name: "Nowe Bistro",
          created_at: "2026-12-30T00:00:00Z",
        }),
      )
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }))
      .mockResolvedValueOnce(
        jsonResponse(201, {
          id: "lamp-new",
          name: "Stolik 1",
          description: "",
          pairing_code: "7K3M-Q9TX",
          paired_at: "2026-12-30T10:00:00Z",
        }),
      );

    renderAt("/pair#7K3M-Q9TX");

    // 1. Redirected to sign-in.
    await screen.findByRole("heading", { name: "Owner sign in" });
    await user.type(screen.getByLabelText("Email"), "new@bistro.pl");
    await user.type(screen.getByLabelText("Password"), "strong-password-123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    // 2. Prompted to create venue first.
    await screen.findByRole("heading", { name: "Create your isolated venue" });
    await user.type(screen.getByLabelText("Venue name"), "Nowe Bistro");
    await user.click(screen.getByRole("button", { name: "Create venue" }));

    // 3. Dialog opens automatically with the preserved code.
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveAttribute("open");
    expect(
      (within(dialog).getByLabelText("Pairing code or link") as HTMLInputElement)
        .value,
    ).toBe("7K3M-Q9TX");

    await user.type(within(dialog).getByLabelText("Table name"), "Stolik 1");
    await user.click(within(dialog).getByRole("button", { name: "Pair lamp" }));
    expect(await screen.findByText("Stolik 1")).toBeInTheDocument();
  });

  it("opens dialog with an explanation and empty code field when /pair link has an invalid or missing code", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }));

    renderAt("/pair#BAD");

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveAttribute("open");
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "missing a valid code",
    );
    expect(
      (within(dialog).getByLabelText("Pairing code or link") as HTMLInputElement)
        .value,
    ).toBe("");
  });

  it("clears a pending pairing code on sign-out so the next user never sees it", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(200, {
          owner: { id: "owner-1", email: "first@bistro.pl" },
          venue: null,
        }),
      )
      .mockResolvedValueOnce(jsonResponse(204))
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }));

    renderAt("/pair#7K3M-Q9TX");
    await screen.findByRole("heading", { name: "Create your isolated venue" });

    // First user signs out without finishing onboarding.
    await user.click(screen.getByRole("button", { name: "Sign out" }));
    await screen.findByRole("heading", { name: "Owner sign in" });

    // Second user signs in on the same browser -> dialog must NOT open with first user's code.
    await user.type(screen.getByLabelText("Email"), "owner@bistro.pl");
    await user.type(screen.getByLabelText("Password"), "strong-password-123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    await screen.findByText("No lamps paired yet");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("redirects to /login and preserves pending pairing code when a lamp request returns 401", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }))
      .mockResolvedValueOnce(
        jsonResponse(401, { error: "authentication required" }),
      )
      .mockResolvedValueOnce(
        jsonResponse(401, { error: "authentication required" }),
      )
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }));

    renderAt("/pair#7K3M-Q9TX");

    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Table name"), "Stolik 5");
    await user.click(within(dialog).getByRole("button", { name: "Pair lamp" }));

    // Redirected to /login because session expired.
    await screen.findByRole("heading", { name: "Owner sign in" });
    await user.type(screen.getByLabelText("Email"), "owner@bistro.pl");
    await user.type(screen.getByLabelText("Password"), "strong-password-123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    // Back on /app with the code still filled in.
    const reopened = await screen.findByRole("dialog");
    expect(reopened).toHaveAttribute("open");
    expect(
      (
        within(reopened).getByLabelText(
          "Pairing code or link",
        ) as HTMLInputElement
      ).value,
    ).toBe("7K3M-Q9TX");
  });

  it("translates every API error code, keeps form values, and refreshes the list on lamp_already_paired", async () => {
    const user = userEvent.setup();
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }))
      .mockResolvedValueOnce(
        jsonResponse(404, {
          error: "pairing code not found",
          code: "unknown_pairing_code",
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(409, {
          error: "already paired elsewhere",
          code: "lamp_paired_elsewhere",
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(409, {
          error: "name taken",
          code: "lamp_name_taken",
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(429, {
          error: "too many attempts",
          code: "too_many_attempts",
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(409, {
          error: "already paired here",
          code: "lamp_already_paired",
          lamp_name: "Stolik 5",
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(200, {
          lamps: [
            {
              id: "lamp-5",
              name: "Stolik 5",
              description: "",
              pairing_code: "7K3M-Q9TX",
              paired_at: "2026-12-30T10:00:00Z",
            },
          ],
        }),
      );

    renderAt("/app");
    await screen.findByText("No lamps paired yet");

    await user.click(screen.getByRole("button", { name: "Pair lamp" }));
    const dialog = screen.getByRole("dialog");
    const codeInput = within(dialog).getByLabelText(
      "Pairing code or link",
    ) as HTMLInputElement;
    const nameInput = within(dialog).getByLabelText(
      "Table name",
    ) as HTMLInputElement;
    const submitBtn = within(dialog).getByRole("button", { name: "Pair lamp" });

    await user.type(codeInput, "7K3M-Q9TX");
    await user.type(nameInput, "Stolik 7");

    // 1. unknown_pairing_code
    await user.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Pairing code not recognized",
    );
    expect(codeInput.value).toBe("7K3M-Q9TX");
    expect(nameInput.value).toBe("Stolik 7");

    // 2. lamp_paired_elsewhere
    await user.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "already paired to another venue",
    );

    // 3. lamp_name_taken
    await user.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "already have a lamp named like that",
    );

    // 4. too_many_attempts
    await user.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Too many failed pairing attempts",
    );

    // 5. lamp_already_paired -> shows existing table name AND refreshes lamp list.
    await user.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      'already paired in your venue as "Stolik 5"',
    );
    expect(await screen.findByText("Stolik 5")).toBeInTheDocument();
    expect(
      fetchMock.mock.calls.filter(([url]) => url === "/api/v1/lamps").length,
    ).toBe(2);
  });

  const lamp = (id: string, name: string) => ({
    id,
    name,
    description: "",
    pairing_code: "7K3M-Q9TX",
    paired_at: "2026-12-30T10:00:00Z",
  });

  async function submitPairing(
    user: ReturnType<typeof userEvent.setup>,
    name: string,
  ) {
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Table name"), name);
    await user.click(within(dialog).getByRole("button", { name: "Pair lamp" }));
  }

  function deferredResponse() {
    let resolve!: (resp: Response) => void;
    const promise = new Promise<Response>((r) => {
      resolve = r;
    });
    return { promise, resolve };
  }

  it("keeps the new lamp when an older list request finishes after pairing", async () => {
    const user = userEvent.setup();
    const slowList = deferredResponse();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockReturnValueOnce(slowList.promise)
      .mockResolvedValueOnce(jsonResponse(201, lamp("lamp-5", "Stolik 5")))
      .mockResolvedValueOnce(
        jsonResponse(200, {
          lamps: [lamp("lamp-bar", "Bar"), lamp("lamp-5", "Stolik 5")],
        }),
      );

    renderAt("/pair#7K3M-Q9TX");
    await submitPairing(user, "Stolik 5");
    expect(await screen.findByText("Stolik 5")).toBeInTheDocument();

    await act(async () => {
      slowList.resolve(jsonResponse(200, { lamps: [lamp("lamp-bar", "Bar")] }));
    });
    expect(screen.getByText("Stolik 5")).toBeInTheDocument();
    expect(screen.getByText("Bar")).toBeInTheDocument();
  });

  it("reloads the full list when pairing succeeds after a failed list request", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(503, { error: "db asleep" }))
      .mockResolvedValueOnce(jsonResponse(201, lamp("lamp-5", "Stolik 5")))
      .mockResolvedValueOnce(
        jsonResponse(200, {
          lamps: [lamp("lamp-bar", "Bar"), lamp("lamp-5", "Stolik 5")],
        }),
      );

    renderAt("/pair#7K3M-Q9TX");
    await screen.findByText(/Could not load your lamps/);
    await submitPairing(user, "Stolik 5");

    expect(await screen.findByText("Bar")).toBeInTheDocument();
    expect(screen.getByText("Stolik 5")).toBeInTheDocument();
  });

  it("never shows a partial list when the list fails both before and after pairing", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(503, { error: "db asleep" }))
      .mockResolvedValueOnce(jsonResponse(201, lamp("lamp-5", "Stolik 5")))
      .mockResolvedValueOnce(jsonResponse(503, { error: "db asleep" }));

    renderAt("/pair#7K3M-Q9TX");
    await screen.findByText(/Could not load your lamps/);
    await submitPairing(user, "Stolik 5");

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
    expect(
      await screen.findByText(/Could not load your lamps/),
    ).toBeInTheDocument();
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
  });

  it("can reopen the dialog after the browser force-closes it during a request that fails", async () => {
    const user = userEvent.setup();
    const slowPair = deferredResponse();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }))
      .mockReturnValueOnce(slowPair.promise);

    renderAt("/pair#7K3M-Q9TX");
    await submitPairing(user, "Stolik 5");
    const dialog = screen.getByRole<HTMLDialogElement>("dialog");

    // The first Escape can be prevented; Chrome makes the second one final.
    await act(async () => {
      dialog.dispatchEvent(new Event("cancel", { cancelable: true }));
    });
    expect(dialog).toHaveAttribute("open");
    await act(async () => {
      dialog.dispatchEvent(new Event("cancel", { cancelable: false }));
      dialog.close();
    });
    await act(async () => {
      slowPair.resolve(
        jsonResponse(404, { error: "x", code: "unknown_pairing_code" }),
      );
    });

    await user.click(screen.getByRole("button", { name: "Pair lamp" }));
    expect(dialog).toHaveAttribute("open");
    expect(within(dialog).getByLabelText("Table name")).toBeEnabled();
  });

  it("focuses the first field the owner has to fill in", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse(200, ownerWithVenue))
      .mockResolvedValueOnce(jsonResponse(200, { lamps: [] }));

    renderAt("/pair#7K3M-Q9TX");
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Table name")).toHaveFocus();

    await user.click(within(dialog).getAllByRole("button", { name: "Cancel" })[0]);
    await user.click(screen.getByRole("button", { name: "Pair lamp" }));
    expect(within(dialog).getByLabelText("Pairing code or link")).toHaveFocus();
    expect(within(dialog).getByLabelText("Pairing code or link")).toHaveValue("");
  });
});
