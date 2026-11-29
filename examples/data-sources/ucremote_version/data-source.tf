data "ucremote_version" "this" {}

output "firmware" {
  value = "${data.ucremote_version.this.model} core ${data.ucremote_version.this.core}"
}
