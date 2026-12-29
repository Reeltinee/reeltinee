// Relative luminance in linear sRGB. Keep the hue and darken only as far
// as needed to read the palette's cream text at 7:1.
function luminance(rgb: number[]) {
  const [r, g, b] = rgb.map((n) => {
    const v = n / 255;
    return v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4;
  });
  return .2126 * r! + .7152 * g! + .0722 * b!;
}

export function titleGround(pixels: Uint8ClampedArray, cream: string) {
  const rgb = [0, 0, 0];
  let weight = 0;
  for (let i = 0; i < pixels.length; i += 4) {
    const color = [pixels[i]!, pixels[i + 1]!, pixels[i + 2]!];
    const w = pixels[i + 3]! * (20 + Math.max(...color) - Math.min(...color));
    color.forEach((v, j) => { rgb[j]! += v * w; });
    weight += w;
  }
  if (!weight) return;
  const text = luminance([1, 3, 5].map((i) => parseInt(cream.slice(i, i + 2), 16)));
  let shade = rgb.map((v) => Math.round(v / weight));
  while ((text + .05) / (luminance(shade) + .05) < 7) shade = shade.map((v) => Math.floor(v * .96));
  return 'rgb(' + shade.join(' ') + ')';
}
