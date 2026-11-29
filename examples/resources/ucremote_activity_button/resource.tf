resource "ucremote_activity_button" "volume_up" {
  activity_id = ucremote_activity.watch_tv.id
  button      = "VOLUME_UP"
  short_press = { entity_id = var.avr_id, cmd_id = "media_player.volume_up" }
  long_press  = { entity_id = var.avr_id, cmd_id = "media_player.volume", params = jsonencode({ volume = 40 }) }
}
