import { withMermaid } from "vitepress-plugin-mermaid";
import { fileURLToPath, URL } from "node:url";

// https://vitepress.dev/reference/site-config
export default withMermaid({
  title: "Metal Maintenance Operator",
  description: "Kubernetes operator for bare-metal maintenance and day-2 operations",
  base: "/metal-maintenance-operator/",
  head: [
    [
      "link",
      {
        rel: "icon",
        href: "https://raw.githubusercontent.com/ironcore-dev/ironcore/refs/heads/main/docs/assets/logo_borderless.svg",
      },
    ],
  ],
  vite: {
    resolve: {
      alias: [
        {
          find: /^.*\/VPFooter\.vue$/,
          replacement: fileURLToPath(
            new URL("./theme/components/VPFooter.vue", import.meta.url),
          ),
        },
      ],
    },
  },
  themeConfig: {
    siteTitle: "MMO",
    // https://vitepress.dev/reference/default-theme-config
    nav: [
      { text: "Home", link: "/" },
      { text: "Documentation", link: "/overview" },
      { text: "IronCore Documentation", link: "https://ironcore-dev.github.io" },
    ],

    editLink: {
      pattern:
        "https://github.com/ironcore-dev/metal-maintenance-operator/edit/main/docs/:path",
      text: "Edit this page on GitHub",
    },

    logo: {
      src: "https://raw.githubusercontent.com/ironcore-dev/ironcore/refs/heads/main/docs/assets/logo_borderless.svg",
      width: 24,
      height: 24,
    },

    search: {
      provider: "local",
    },

    sidebar: [
      {
        items: [
          { text: "Overview", link: "/overview" },
          {
            text: "Installation",
            collapsed: true,
            items: [
              { text: "Kustomize", link: "/installation/kustomize" },
              { text: "Helm", link: "/installation/helm" },
              { text: "Configuration", link: "/installation/configuration" },
            ],
          },
          {
            text: "Architecture",
            collapsed: false,
            items: [
              { text: "Overview", link: "/architecture" },
              { text: "Sanitization", link: "/sanitization" },
              { text: "Readiness Gates", link: "/concepts/readiness-gates" },
            ],
          },
          { text: "API Groups", link: "/api-groups/" },
        ],
      },
      {
        text: "Baseboard",
        link: "/api-groups/baseboard/",
        collapsed: true,
        items: [
          { text: "BMCCertificate", link: "/concepts/baseboard/bmccertificate" },
          { text: "BMCSettings", link: "/concepts/baseboard/bmcsettings" },
          { text: "BMCSettingsSet", link: "/concepts/baseboard/bmcsettingsset" },
          { text: "BMCUser", link: "/concepts/baseboard/bmcuser" },
          { text: "BMCUserRotation", link: "/concepts/baseboard/bmcuserrotation" },
          { text: "BMCUserSet", link: "/concepts/baseboard/bmcuserset" },
          { text: "BMCVersion", link: "/concepts/baseboard/bmcversion" },
          { text: "BMCVersionSet", link: "/concepts/baseboard/bmcversionset" },
        ],
      },
      {
        text: "System",
        link: "/api-groups/system/",
        collapsed: true,
        items: [
          { text: "BIOSSettings", link: "/concepts/system/biossettings" },
          { text: "BIOSSettingsSet", link: "/concepts/system/biossettingsset" },
          { text: "BIOSVersion", link: "/concepts/system/biosversion" },
          { text: "BIOSVersionSet", link: "/concepts/system/biosversionset" },
          { text: "FirmwareUpdate", link: "/concepts/system/firmwareupdate" },
          { text: "FirmwareUpdateSet", link: "/concepts/system/firmwareupdateset" },
        ],
      },
      {
        text: "Maintenance",
        link: "/api-groups/maintenance/",
        collapsed: true,
        items: [
          { text: "ServerMaintenance", link: "/concepts/maintenance/servermaintenance" },
        ],
      },
      {
        text: "Discovery",
        link: "/api-groups/discovery/",
        collapsed: true,
        items: [
          { text: "Metadata", link: "/concepts/discovery/metadata" },
        ],
      },
      {
        text: "Readiness",
        link: "/api-groups/readiness/",
        collapsed: true,
        items: [
          { text: "ServerWiring", link: "/concepts/readiness/serverwiring" },
        ],
      },
      {
        text: "Vendor Console",
        link: "/api-groups/vendorconsole/",
        collapsed: true,
        items: [
          { text: "Console", link: "/concepts/vendorconsole/console" },
        ],
      },
      {
        text: "Development",
        collapsed: false,
        items: [
          { text: "Documentation", link: "/development/dev_docs" },
        ],
      },
      {
        text: "Contributing",
        collapsed: false,
        items: [
          {
            text: "Contributing Guide",
            link: "https://ironcore.dev/community/contributing.html",
          },
        ],
      },
    ],

    socialLinks: [
      {
        icon: "github",
        link: "https://github.com/ironcore-dev/metal-maintenance-operator",
      },
    ],
  },
});
