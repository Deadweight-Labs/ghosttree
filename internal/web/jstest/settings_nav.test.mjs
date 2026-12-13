// REQ-844: the settings pages show one section at a time, named by the address. The anchors of
// the old profile page (#sprache, #benachrichtigungen) are answered by the data-alias of the links.
import test from "node:test";
import assert from "node:assert/strict";
import { loadPage } from "./dom.mjs";

const page = `<div class="setlayout"><nav class="snav">
<a href="#profile" data-alias="anmeldung password">Profile</a>
<a href="#language" data-alias="sprache">Language</a>
<a href="#notifications" data-alias="benachrichtigungen">Notifications</a>
<a href="/ui/account/tokens">Devices</a>
</nav><div>
<div class="sh2" id="profile"><h2>Profile</h2></div><div class="box" id="p-box">name</div><h3 id="anmeldung">Sign-in</h3>
<div class="sh2" id="language"><h2>Language</h2></div><div class="box" id="l-box">pick</div>
<div class="sh2" id="notifications"><h2>Notifications</h2></div><div class="box" id="n-box">switches</div>
</div></div>`;

function open(hash) {
  const p = loadPage(page, { url: "http://localhost/ui/settings" + hash, scripts: [] });
  p.run("ui-settings.js");
  const shown = () => [...p.document.querySelectorAll(".sh2")].filter((h) => !h.hidden).map((h) => h.id);
  const on = () => [...p.document.querySelectorAll(".snav a.on")].map((a) => a.getAttribute("href"));
  return { p, shown, on };
}

test("without an address the first section opens", () => {
  const { shown, on } = open("");
  assert.deepEqual(shown(), ["profile"]);
  assert.deepEqual(on(), ["#profile"]);
});

test("a section is opened by its id", () => {
  const { shown, on } = open("#notifications");
  assert.deepEqual(shown(), ["notifications"]);
  assert.deepEqual(on(), ["#notifications"]);
});

test("the old anchors open the section that took their place", () => {
  for (const [hash, want] of [["#sprache", "language"], ["#benachrichtigungen", "notifications"], ["#anmeldung", "profile"], ["#password", "profile"]]) {
    const { shown } = open(hash);
    assert.deepEqual(shown(), [want], hash);
  }
});

test("an anchor nobody knows opens the first section", () => {
  assert.deepEqual(open("#nothing").shown(), ["profile"]);
});
