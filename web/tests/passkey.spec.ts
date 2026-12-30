import { expect, type Page, test } from "@playwright/test";

import { IdentityService } from "../src/gen/firekeeper/v1/identity_pb";
import { CloudflareService } from "../src/gen/firekeeper/v1/cloudflare_pb";
import { TailnetService, TailnetState } from "../src/gen/firekeeper/v1/tailnet_pb";
import { clusterIn, Refusal } from "./controller";
import { expectUsable } from "./usable";

const origin = "https://firekeeper.example.ts.net";
const fingerprint = "3QHQT-YA3VE-UCT6C-MGH5P";
const challenge = "3q2-796tvu_erb7v3q2-7w";

/** The controller as a browser in the tailnet sees it, with a phone that approves each use of a passkey. */
class TailnetVisit {
  session: "none" | "waiting" | "open" = "none";
  approved = true;
  readonly steps: { step: string; body: any }[] = [];

  constructor(private readonly page: Page) {}

  async start(path: string) {
    const devtools = await this.page.context().newCDPSession(this.page);
    await devtools.send("WebAuthn.enable");
    await devtools.send("WebAuthn.addVirtualAuthenticator", {
      options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true },
    });
    await this.page.route(`${origin}/**`, async (route) => {
      const response = await route.fetch({ url: route.request().url().replace(origin, "http://127.0.0.1:4173") });
      await route.fulfill({ response });
    });
    await clusterIn("fresh")
      .on(IdentityService.method.whoAmI, () => {
        if (this.session === "none") return new Refusal("unauthenticated", "the session ended", 401);
        if (this.session === "waiting") return new Refusal("permission_denied", "an admin must approve this key first", 403);
        return { device: { id: "d-phone", name: "iPhone" }, authorityId: "1f0c", controllerVersion: "0.1.0" };
      })
      .attach(this.page);
    await this.page.route(`${origin}/passkey/*`, (route) => {
      const step = new URL(route.request().url()).pathname.slice("/passkey/".length);
      const body = route.request().postDataJSON();
      this.steps.push({ step, body });
      return this.answer(step, body) === "refused" ? route.fulfill({ status: 403, body: "the invitation is not valid\n" }) : route.fulfill({ json: this.answer(step, body) });
    });
    await this.page.goto(origin + path);
  }

  private answer(step: string, body: any): unknown {
    switch (step) {
      case "new-options":
        if (body.secret !== "good-secret") return "refused";
        return {
          ceremony: "c1",
          options: {
            rp: { id: "firekeeper.example.ts.net", name: "Firekeeper" }, user: { id: "AAECAwQFBgc", name: body.name, displayName: body.name }, challenge,
            pubKeyCredParams: [{ type: "public-key", alg: -7 }], authenticatorSelection: { residentKey: "required", userVerification: "required" },
          },
        };
      case "sign-in-options":
        return { ceremony: "c2", options: { challenge, rpId: "firekeeper.example.ts.net", userVerification: "required" } };
      case "sign-out":
        this.session = "none";
        return null;
      default:
        this.session = this.approved ? "open" : "waiting";
        return { approved: this.approved, fingerprint };
    }
  }
}

test("a phone joins, waits for the approval, and signs in again later", async ({ page }) => {
  const visit = new TailnetVisit(page);
  visit.approved = false;
  await visit.start("/join#good-secret");
  await expect(page.getByRole("heading", { name: "Add this device" })).toBeVisible();
  await expectUsable(page);
  await page.getByLabel("Name of this device").fill("my phone");
  await page.getByRole("button", { name: "Create passkey" }).click();
  await expect(page.getByText(fingerprint)).toBeVisible();
  await expectUsable(page);
  expect(page.url()).not.toContain("good-secret");
  expect(visit.steps[0].body).toEqual({ secret: "good-secret", name: "my phone" });
  expect(visit.steps[1].body).toMatchObject({ ceremony: "c1", credential: { type: "public-key", response: { attestationObject: expect.any(String) } } });

  visit.approved = true;
  visit.session = "open";
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();

  await page.goto(`${origin}/settings`);
  await expect(page.getByRole("heading", { name: "Remote access" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Disconnect", exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await expectUsable(page);
  await page.getByRole("button", { name: "Sign in with a passkey" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
  expect(visit.steps.at(-1)!.body).toMatchObject({ ceremony: "c2", credential: { response: { signature: expect.any(String), userHandle: "AAECAwQFBgc" } } });
});

test("a used invitation says so before the phone makes a passkey", async ({ page }) => {
  const visit = new TailnetVisit(page);
  await visit.start("/join#used-secret");
  await page.getByRole("button", { name: "Create passkey" }).click();
  await expect(page.getByText("the invitation is not valid")).toBeVisible();
  expect(visit.steps.map(({ step }) => step)).toEqual(["new-options"]);
});

test("an invitation shows a code for the camera of a phone", async ({ page }) => {
  const link = `${origin}/join#AAECAwQFBgcICQoLDA0ODw`;
  const controller = clusterIn("fresh").on(IdentityService.method.inviteDevice, () => ({ token: "fk1-example", link }));
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Invite device" }).click();
  await page.getByRole("button", { name: "Create invitation" }).click();
  await expect(page.getByRole("img", { name: "QR code of the link" })).toBeVisible();
  await expect(page.getByText("fk device join fk1-example")).toBeVisible();
  await expectUsable(page);
});

test("the controller connects to Tailscale from the settings", async ({ page }) => {
  let state = TailnetState.OFF;
  const controller = clusterIn("fresh")
    .on(TailnetService.method.get, () => ({ tailnet: { state, loginUrl: "https://login.tailscale.com/a/0123456789ab" } }))
    .on(TailnetService.method.connect, () => {
      state = TailnetState.NEEDS_LOGIN;
      return {};
    });
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Connect" }).click();
  await expect(page.getByRole("link", { name: "Sign in to Tailscale" })).toHaveAttribute("href", "https://login.tailscale.com/a/0123456789ab");
});

test("the cluster connects to Cloudflare from the settings", async ({ page }) => {
  let apiKey = "";
  const controller = clusterIn("fresh")
    .on(CloudflareService.method.get, () => ({ cloudflare: apiKey ? { connected: true, domains: ["example.com"] } : {} }))
    .on(CloudflareService.method.connect, (request) => {
      apiKey = request.apiKey;
      return {};
    });
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Connect account" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: "Connect" }).click();
  await expect(dialog.getByText("Enter an API key.")).toBeVisible();
  await dialog.getByLabel("API key").fill("example-key");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByText("sudo firekeeper-agent-setup cloudflare")).toBeVisible();
  expect(apiKey).toBe("example-key");
});

test("remote appearance stays in this browser without a new sign-in", async ({ page }, info) => {
  const visit = new TailnetVisit(page);
  visit.session = "open";
  await visit.start("/settings#appearance");
  const bonfire = info.project.name.startsWith("bonfire-");
  await page.route(origin + "/settings*", async (route) => {
    const cookie = (await route.request().headerValue("cookie")) ?? "";
    return route.fulfill({
      path: cookie.includes("__Host-firekeeper-appearance=bonfire") ? "dist/bonfire/index.html" : "dist/index.html",
      contentType: "text/html",
    });
  });
  await page.getByRole("button", { name: bonfire ? "Switch to Carbon" : "Switch to Bonfire" }).click();
  await page.getByRole("button", { name: "Switch and reload" }).click();
  await expect(page.getByRole("button", { name: bonfire ? "Switch to Bonfire" : "Switch to Carbon" })).toBeVisible();
  const choice = (await page.context().cookies(origin)).find((cookie) => cookie.name === "__Host-firekeeper-appearance");
  expect(choice).toMatchObject({ value: bonfire ? "carbon" : "bonfire", secure: true, path: "/", sameSite: "Lax" });
  expect(visit.steps).toEqual([]);
});
