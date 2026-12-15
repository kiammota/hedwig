import test from "node:test";
import assert from "node:assert/strict";

import { api, setAdminTokenProvider } from "./api.js";

test("template management API uses admin bearer token and service-scoped routes", async () => {
  const originalFetch = globalThis.fetch;
  const calls = [];
  const document = {
    service: "alpha",
    default_locale: "pt-BR",
    templates: {
      login: {
        email: { "pt-BR": { from_name: "Alpha", subject: "Código", text: "{{.code}}" } },
      },
    },
  };

  setAdminTokenProvider(() => "admin-template-token");
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init });
    return new Response(JSON.stringify({ ok: true }), { status: 200 });
  };

  try {
    await api.getTemplate("alpha");
    await api.saveTemplate("alpha", document);
    await api.deleteTemplate("alpha");

    assert.deepEqual(calls.map((call) => [call.init.method, call.url]), [
      ["GET", "/hedwig/console/api/templates/alpha"],
      ["PUT", "/hedwig/console/api/templates/alpha"],
      ["DELETE", "/hedwig/console/api/templates/alpha"],
    ]);
    for (const call of calls) {
      assert.equal(call.init.headers.Authorization, "Bearer admin-template-token");
    }
    assert.equal(calls[1].init.headers["X-Requested-With"], "HedwigConsole");
    assert.deepEqual(JSON.parse(calls[1].init.body), { document });
    assert.equal(calls[2].init.headers["X-Requested-With"], "HedwigConsole");
  } finally {
    globalThis.fetch = originalFetch;
    setAdminTokenProvider(null);
  }
});
