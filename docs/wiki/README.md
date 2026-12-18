---
layout: guide
title: Documentation
nav: home
permalink: /wiki/
---

# ModRack documentation

Set up a private registry for your team's modules, providers, and remote state.
The current release is intended for local evaluation, not production.
The web interface supports local username/password accounts. Terraform and
OpenTofu can sign in through the web application, and CI can use personal tokens
without an interactive login.
External identity providers such as Microsoft Entra ID are not implemented.

<a id="current-scope"></a>

## Get started

<a id="local-quickstart"></a>

Follow the [local quickstart]({{ '/wiki/getting-started/' | relative_url }})
to configure credentials, trust the development certificate, and start ModRack.

## Work with your registry

<a id="register-a-module-and-publish-versions"></a>
<a id="use-a-module"></a>
<a id="roles-and-tokens"></a>
<a id="create-local-users"></a>
<a id="remote-state"></a>
<a id="register-and-publish-a-provider"></a>
<a id="install-providers-with-terraform"></a>
<a id="install-providers"></a>
<a id="architecture-and-extension-points"></a>

- [Modules]({{ '/wiki/modules/' | relative_url }}): register a Git repository,
  publish versions, and install a module.
- [Providers]({{ '/wiki/providers/' | relative_url }}): publish provider packages
  and configure a private registry or mirror.
- [Remote state]({{ '/wiki/remote-state/' | relative_url }}): configure a
  workspace and understand state storage and locking.
- [Access and users]({{ '/wiki/access/' | relative_url }}): manage local accounts,
  namespace roles, and [personal tokens for automation]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}).
- [Architecture]({{ '/wiki/architecture/' | relative_url }}): explore service
  boundaries and extension points.

## Client compatibility

Integration tests cover Terraform 1.17.3 and OpenTofu 1.13.12 for module
downloads, provider installation, and local execution with remote state.
OpenTofu interactive login was also verified in an isolated test with browser
authorization simulated. Module downloads need separate Git credentials; see
the [module guide]({{ '/wiki/modules/#use-a-module' | relative_url }}).

State is not encrypted by the application, and account password changes and
recovery are not yet available. Review the security notes in the guides before
using this project.
