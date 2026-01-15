#!/usr/bin/env python3
"""Generate podcast cover art for Listen Later"""
from PIL import Image, ImageDraw, ImageFont
from pathlib import Path
import sys

def create_cover_art(output_path: Path, size: int = 3000):
    """Create a professional podcast cover art image"""

    # Create image with gradient background
    img = Image.new('RGB', (size, size), color='white')
    draw = ImageDraw.Draw(img)

    # Create gradient background (blue to purple)
    for y in range(size):
        # Gradient from blue (#2563eb) to purple (#7c3aed)
        r = int(37 + (124 - 37) * y / size)
        g = int(99 + (58 - 99) * y / size)
        b = int(235 + (237 - 235) * y / size)
        draw.rectangle([(0, y), (size, y + 1)], fill=(r, g, b))

    # Add text
    try:
        # Try to use a nice font if available
        try:
            title_font = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", size=int(size * 0.18))
            subtitle_font = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf", size=int(size * 0.08))
        except:
            # Fallback to default font
            title_font = ImageFont.load_default()
            subtitle_font = ImageFont.load_default()

        # Main title "LISTEN"
        title1 = "LISTEN"
        bbox1 = draw.textbbox((0, 0), title1, font=title_font)
        title1_width = bbox1[2] - bbox1[0]
        title1_height = bbox1[3] - bbox1[1]
        title1_x = (size - title1_width) // 2
        title1_y = int(size * 0.30)

        # Draw text with shadow for depth
        shadow_offset = int(size * 0.01)
        draw.text((title1_x + shadow_offset, title1_y + shadow_offset), title1, font=title_font, fill=(0, 0, 0, 128))
        draw.text((title1_x, title1_y), title1, font=title_font, fill='white')

        # Second title "LATER"
        title2 = "LATER"
        bbox2 = draw.textbbox((0, 0), title2, font=title_font)
        title2_width = bbox2[2] - bbox2[0]
        title2_x = (size - title2_width) // 2
        title2_y = title1_y + title1_height + int(size * 0.02)

        draw.text((title2_x + shadow_offset, title2_y + shadow_offset), title2, font=title_font, fill=(0, 0, 0, 128))
        draw.text((title2_x, title2_y), title2, font=title_font, fill='white')

        # Subtitle
        subtitle = "Your Personal Audio Queue"
        bbox3 = draw.textbbox((0, 0), subtitle, font=subtitle_font)
        subtitle_width = bbox3[2] - bbox3[0]
        subtitle_x = (size - subtitle_width) // 2
        subtitle_y = title2_y + title1_height + int(size * 0.08)

        draw.text((subtitle_x + shadow_offset // 2, subtitle_y + shadow_offset // 2), subtitle, font=subtitle_font, fill=(0, 0, 0, 128))
        draw.text((subtitle_x, subtitle_y), subtitle, font=subtitle_font, fill='white')

    except Exception as e:
        print(f"Warning: Could not add text: {e}", file=sys.stderr)

    # Draw a decorative element (rounded rectangle frame)
    margin = int(size * 0.05)
    corner_radius = int(size * 0.03)

    # Outer frame
    for thickness in range(int(size * 0.015)):
        draw.rounded_rectangle(
            [(margin + thickness, margin + thickness),
             (size - margin - thickness, size - margin - thickness)],
            radius=corner_radius,
            outline='white',
            width=2
        )

    # Save image
    img.save(output_path, 'JPEG', quality=95, optimize=True)
    print(f"Created cover art: {output_path}")
    print(f"Size: {size}x{size}px")
    print(f"File size: {output_path.stat().st_size / 1024:.1f} KB")

if __name__ == '__main__':
    # Create static directory if it doesn't exist
    static_dir = Path(__file__).parent / 'static'
    static_dir.mkdir(exist_ok=True)

    # Generate cover art
    output_file = static_dir / 'podcast-cover.jpg'
    create_cover_art(output_file, size=3000)
