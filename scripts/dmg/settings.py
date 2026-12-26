# Layout of the Trace Engine disk image window, for dmgbuild.
#   dmgbuild -s scripts/dmg/settings.py -D app="…/Trace Engine.app" -D background=…/background.tiff "Trace Engine" out.dmg
import os.path

app = defines["app"]  # noqa: F821 (dmgbuild provides defines)
appname = os.path.basename(app)

format = "UDZO"
filesystem = "HFS+"
files = [app]
symlinks = {"Applications": "/Applications"}
icon = os.path.join(app, "Contents", "Resources", "AppIcon.icns")  # the disk's own icon

background = defines["background"]  # noqa: F821
window_rect = ((200, 120), (600, 380))
default_view = "icon-view"
show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
icon_size = 112
text_size = 13
icon_locations = {appname: (160, 180), "Applications": (440, 180)}
hide_extensions = [appname]
