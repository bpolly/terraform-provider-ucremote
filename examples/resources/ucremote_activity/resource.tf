resource "ucremote_activity" "watch_tv" {
  name = { en = "Watch TV" }
  icon = "uc:tv"
  # A set: order does not matter.
  entity_ids = [var.tv_id, var.avr_id, ucremote_macro.fix_inputs.id]

  prevent_sleep = true
  ready_check   = true

  on_sequence = [
    { command = { entity_id = var.tv_id, cmd_id = "media_player.on" } },
    { delay = 1500 },
    { command = { entity_id = ucremote_macro.fix_inputs.id, cmd_id = "macro.run" } },
  ]
  off_sequence = [
    { command = { entity_id = var.tv_id, cmd_id = "media_player.off" } },
    { command = { entity_id = var.avr_id, cmd_id = "media_player.off" } },
  ]
}
