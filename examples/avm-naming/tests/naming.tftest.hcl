run "generated_names_follow_conventions" {
  command = plan

  assert {
    condition     = output.resource_group_name == "rg-demo-dev-001"
    error_message = "The resource group name should include the resource prefix, suffix, and instance."
  }

  assert {
    condition     = output.storage_account_name == "stdemodev001"
    error_message = "The storage account name should be lowercase and contain no separators."
  }
}

run "random_provider_generates_identifier" {
  command = apply

  assert {
    condition     = can(regex("^[0-9a-f]{8}$", output.random_identifier))
    error_message = "The random provider should generate a four-byte hexadecimal identifier."
  }
}
