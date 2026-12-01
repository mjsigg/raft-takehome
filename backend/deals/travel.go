package deals

import "math"

func categoryDwellMin(cat Category) int {
	switch cat {
	case CategoryFoodDrink:
		return 35
	case CategoryAttraction:
		return 45
	default:
		return 20
	}
}

// DwellMinutes is how long a stop is assumed to take.
func DwellMinutes(cat Category) int { return categoryDwellMin(cat) }

// DistanceMiles is the straight-line distance between two points, not a driving distance.
func DistanceMiles(a, b Coords) float64 {
	return haversineMiles(a.Lat, a.Lon, b.Lat, b.Lon)
}

func haversineMiles(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 3958.8
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return r * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}
