---
# https://vitepress.dev/reference/default-theme-home-page
layout: home

hero:
  name: Metal Maintenance Operator
  text: Day-2 operations, declaratively.
  tagline: Firmware, configuration, credentials, discovery and sanitization for bare-metal fleets, built on metal-operator.
  image:
    src: https://raw.githubusercontent.com/ironcore-dev/ironcore/refs/heads/main/docs/assets/logo_borderless.svg
    alt: IronCore logo
  actions:
    - theme: brand
      text: Explore the architecture
      link: /architecture
    - theme: alt
      text: Browse API groups
      link: /api-groups/

features:
  - icon: ⚙️
    title: BMC and BIOS operations
    details: Apply configuration and roll firmware versions out to one server or an entire selected fleet.
    link: /api-groups/baseboard/
    linkText: Explore baseboard APIs
  - icon: 🧭
    title: Controlled maintenance
    details: Coordinate exclusive maintenance windows with priorities, owner approval, and explicit readiness gates.
    link: /concepts/readiness-gates
    linkText: See readiness gating
  - icon: 🔐
    title: Credentials and certificates
    details: Onboard BMC users, rotate passwords without losing access, and manage BMC TLS certificates.
    link: /api-groups/baseboard/
    linkText: Manage BMC access
  - icon: 🔎
    title: Discovery and wiring checks
    details: Collect hardware inventory, then validate interfaces and LLDP neighbors against the expected topology.
    link: /api-groups/discovery/
    linkText: Discover your hardware
  - icon: 🧹
    title: Controlled decommissioning
    details: Boot a dedicated sanitizer, erase eligible disks, and finish with an authenticated callback and cleanup.
    link: /sanitization
    linkText: Follow the sanitization flow
  - icon: 🧩
    title: Built on metal-operator
    details: Extend its server, BMC, claim, and readiness APIs without replacing its provisioning responsibilities.
    link: /architecture
    linkText: Understand the extension model
---

<div class="mmo-home-section">
  <div class="mmo-eyebrow">FROM PROVISIONING TO DAY-2</div>
  <h2>Extend the server lifecycle.</h2>
  <p class="mmo-lead">
    Metal-operator provides the server and provisioning primitives. MMO uses those primitives for focused day-2 workflows. Both operators coordinate through Kubernetes resources and conditions.
  </p>

  <div class="mmo-bridge" role="group" aria-label="metal-operator and MMO relationship">
    <div class="mmo-operator-card">
      <div class="mmo-card-label">CORE</div>
      <h3>metal-operator</h3>
      <p>Servers, BMCs, claims, and provisioning</p>
    </div>
    <div class="mmo-connector">
      <div class="mmo-connector-line"></div>
      <span>Kubernetes API</span>
      <div class="mmo-connector-line"></div>
    </div>
    <div class="mmo-operator-card mmo-operator-card-accent">
      <div class="mmo-card-label">EXTENSION</div>
      <h3>MMO</h3>
      <p>Configuration, maintenance, and sanitization</p>
    </div>
  </div>

  <div class="mmo-workflow">
    <div class="mmo-workflow-step">
      <span class="mmo-step-number">01</span>
      <div>
        <h3>Declare the operation</h3>
        <p>Choose a resource, target a server or selector, and provide the desired state.</p>
      </div>
    </div>
    <div class="mmo-workflow-step">
      <span class="mmo-step-number">02</span>
      <div>
        <h3>Coordinate access</h3>
        <p>MMO waits for prerequisites and obtains an exclusive maintenance window.</p>
      </div>
    </div>
    <div class="mmo-workflow-step">
      <span class="mmo-step-number">03</span>
      <div>
        <h3>Reconcile and report</h3>
        <p>Controllers apply the change, publish status, and release the server for its next operation.</p>
      </div>
    </div>
  </div>
</div>
