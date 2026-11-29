data "ucremote_integrations" "all" {}

output "disconnected" {
  value = [for i in data.ucremote_integrations.all.integrations : i.integration_id if i.device_state != "CONNECTED"]
}
