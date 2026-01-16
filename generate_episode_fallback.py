#!/usr/bin/env python3
"""Generate fallback episode artwork for Listen Later"""
from PIL import Image, ImageDraw, ImageFont
from pathlib import Path
import sys

def create_episode_fallback(output_path: Path, size: int = 1400):
    """Create a simple fallback episode artwork"""

    # Create image with solid background
    img = Image.new('RGB', (size, size), color='#4F46E5')  # Indigo color
    draw = ImageDraw.Draw(img)

    # Add a simple icon/symbol - a play button circle
    center_x = size // 2
    center_y = size // 2

    # Outer circle (semi-transparent white)
    circle_radius = int(size * 0.25)
    circle_bbox = [
        (center_x - circle_radius, center_y - circle_radius),
        (center_x + circle_radius, center_y + circle_radius)
    ]
    draw.ellipse(circle_bbox, fill='white', outline='white')

    # Play triangle
    triangle_size = int(size * 0.12)
    triangle_offset = int(size * 0.02)  # Offset to center visually
    triangle = [
        (center_x - triangle_size // 2 + triangle_offset, center_y - triangle_size),
        (center_x - triangle_size // 2 + triangle_offset, center_y + triangle_size),
        (center_x + triangle_size + triangle_offset, center_y)
    ]
    draw.polygon(triangle, fill='#4F46E5')

    # Add text "Episode"
    try:
        try:
            font = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", size=int(size * 0.08))
        except:
            font = ImageFont.load_default()

        text = "EPISODE"
        bbox = draw.textbbox((0, 0), text, font=font)
        text_width = bbox[2] - bbox[0]
        text_x = (size - text_width) // 2
        text_y = int(size * 0.75)

        # Shadow
        shadow_offset = int(size * 0.005)
        draw.text((text_x + shadow_offset, text_y + shadow_offset), text, font=font, fill=(0, 0, 0, 64))
        draw.text((text_x, text_y), text, font=font, fill='white')
    except Exception as e:
        print(f"Warning: Could not add text: {e}", file=sys.stderr)

    # Save image
    img.save(output_path, 'JPEG', quality=90, optimize=True)
    print(f"Created episode fallback: {output_path}")
    print(f"Size: {size}x{size}px")
    print(f"File size: {output_path.stat().st_size / 1024:.1f} KB")

if __name__ == '__main__':
    # Create static directory if it doesn't exist
    static_dir = Path(__file__).parent / 'static'
    static_dir.mkdir(exist_ok=True)

    # Generate fallback episode artwork
    output_file = static_dir / 'episode-fallback.jpg'
    create_episode_fallback(output_file, size=1400)
