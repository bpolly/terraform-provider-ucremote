data "ucremote_entities" "avr" {
  entity_type   = "media_player"
  name_contains = "receiver"
}

locals {
  avr = data.ucremote_entities.avr.entities[0].entity_id
}

resource "ucremote_macro" "fix_inputs" {
  name       = { en = "Fix inputs" }
  entity_ids = [local.avr]
  sequence = [
    { command = { entity_id = local.avr, cmd_id = "media_player.on" } },
    { delay = 2000 },
    # Drivers that publish no source_list accept free text.
    { command = { entity_id = local.avr, cmd_id = "media_player.select_source", params = jsonencode({ source = "HDMI 1" }) } },
  ]
}
