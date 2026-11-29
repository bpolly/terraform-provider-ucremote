resource "ucremote_activity_page" "lights" {
  activity_id = ucremote_activity.watch_tv.id
  name        = "Lights"
  grid_width  = 4
  grid_height = 6
  items = [
    { type = "text", text = "Lights 50%", x = 0, y = 0, width = 2, command = { entity_id = var.light_id, cmd_id = "light.brightness_percent", params = jsonencode({ brightness_percent = 50 }) } },
    { type = "icon", icon = "uc:light", x = 2, y = 0, command = { entity_id = var.light_id, cmd_id = "light.toggle" } },
    { type = "media_player", media_player_id = var.tv_id, x = 0, y = 2, width = 4, height = 3 },
  ]
}
