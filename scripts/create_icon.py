"""Render the application's geometric shelf mark for Windows resources."""
from pathlib import Path
from PIL import Image, ImageDraw

root = Path(__file__).resolve().parent.parent
image = Image.new('RGBA', (512, 512))
draw = ImageDraw.Draw(image)
draw.rounded_rectangle((16, 16, 496, 496), radius=112, fill='#D4E4BB')
draw.rounded_rectangle((116, 190, 346, 378), radius=28, outline='#3D5D37', width=18)
draw.rounded_rectangle((157, 142, 389, 334), radius=27, fill='#D4E4BB', outline='#3D5D37', width=18)
draw.rounded_rectangle((157, 142, 247, 180), radius=18, fill='#D4E4BB', outline='#3D5D37', width=18)
draw.rectangle((177, 157, 233, 181), fill='#D4E4BB')
draw.line((207, 237, 337, 237), fill='#72915B', width=17)
draw.line((207, 276, 296, 276), fill='#72915B', width=17)
(root / 'build' / 'windows').mkdir(parents=True, exist_ok=True)
image.save(root / 'build' / 'appicon.png')
image.save(root / 'build' / 'windows' / 'icon.ico', sizes=[(16,16),(32,32),(48,48),(64,64),(128,128),(256,256)])
