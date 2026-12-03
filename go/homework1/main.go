package main

import (
	"fmt"
	"sort"
)

func main() {
	fmt.Printf("只出现一次的数字, %d\n", singleNumber([]int{4, 1, 2, 1, 4}))
	fmt.Printf("返回一样的数字, %t\n", isPalindrome(121))
	fmt.Printf("返回不一样的数字, %t\n", isPalindrome(-121))
	fmt.Printf("有效的括号, %t\n", checkValidParentheses("([])"))
	fmt.Printf("最长公共前缀, %s\n", findLongestPrefix([]string{"flower", "flow", "flown"}))
	fmt.Printf("加一, %v\n", plusOne([]int{1, 2, 3, 4, 5, 6, 7}))

	fmt.Printf("删除有序数组中的重复项, %d\n", removeDuplicatesFromSortedArray([]int{1, 2, 3}))
	fmt.Printf("合并区间, %v\n", mergeIntervals([][]int{{1, 3}, {2, 6}, {8, 10}, {15, 18}}))
	fmt.Printf("两数之和, %v\n", twoSum([]int{1, 2, 3, 4, 5}, 4))
}

// 只出现一次的数字
func singleNumber(nums []int) int {
	numMap := make(map[int]int)
	for _, value := range nums {
		numMap[value]++
	}

	for key, value := range numMap {
		if value == 1 {
			return key
		}
	}
	return 0
}

// 回文数 比如：121 -> 121
func isPalindrome(x int) bool {
	// 负数 ： -121 -> 121- 就不对了
	if x < 0 {
		return false
	}

	original := x // 先把原数存起来！因为后面 x 会被循环改掉
	rev := 0      // 用来装反转后的数

	for x > 0 {
		d := x % 10      //1.拿到 x的最后一位
		rev = rev*10 + d // 把最后一位接到rev右边
		x = x / 10       //把最后一位删除 x: 12
	}
	return rev == original //反转和原文一样
}

// 有效的括号
func checkValidParentheses(s string) bool {
	//做好匹配
	pair := map[rune]rune{
		')': '(',
		']': '[',
		'}': '{',
	}
	//拿到最新的放到数组
	var stack []rune

	for _, ch := range s {
		switch ch {
		case '(', '[', '{':
			//拿到最新的放到数组
			stack = append(stack, ch)
		case ')', ']', '}':
			//看看数组还有没有或者看看当前数组最新的一位是否是当前字符匹配的一样，否就是还没有找到
			if len(stack) == 0 || stack[len(stack)-1] != pair[ch] {
				return false
			}
			//保留前面那部分
			stack = stack[:len(stack)-1]
		}
	}
	return len(stack) == 0
}

// 最长公共前缀
func findLongestPrefix(words []string) string {
	if len(words) == 0 {
		return ""
	}

	prefix := words[0]

	for i := 1; i < len(words); i++ {
		//从第二个开始
		word := words[i]
		j := 0
		for j < len(prefix) && j < len(word) && prefix[j] == word[j] {
			j++
		}
		prefix = prefix[:j]
		if prefix == "" {
			return ""
		}
	}
	return prefix

}

// 加1 接就溢出 笔算
func plusOne(digits []int) []int {
	//从最后一位往左
	for i := len(digits) - 1; i >= 0; i-- {
		//先加+1
		digits[i]++
		fmt.Println(digits[i])
		//没到10结束
		if digits[i] < 10 {
			return digits
		}
		// 到 10 了，变 0，继续往前
		digits[i] = 0 // 全是 9，前面补个 1
	}

	//针对9999999999等
	return append([]int{1}, digits...)
}

// 删除有序数组中的重复项
func removeDuplicatesFromSortedArray(nums []int) int {
	if len(nums) == 0 { // 空数组直接返回 0
		return 0
	}
	//慢指针,有变化才更新
	i := 0
	// j快指针
	for j := 1; j < len(nums); j++ {
		if nums[i] != nums[j] {
			i++
			nums[i] = nums[j]
		}
	}
	return i + 1
}

// 合并区间
func mergeIntervals(intervals [][]int) [][]int {
	if len(intervals) == 0 {
		return [][]int{}
	}

	//对切片排序
	sort.Slice(intervals, func(i, j int) bool {
		return intervals[i][0] < intervals[j][0]
	})

	//先放第一个 [[1,3]]
	results := [][]int{intervals[0]}
	for i := 1; i < len(intervals); i++ {
		//上一个合并好的区间
		last := results[len(results)-1]
		if last[1] >= intervals[i][0] { // 重叠
			if intervals[i][1] > last[1] {
				last[1] = intervals[i][1] // 结束取大的
			}
		} else {
			results = append(results, intervals[i])
		}
	}
	return results
}

// 两数之和
func twoSum(nums []int, target int) []int {
	seen := make(map[int]int)

	for i, x := range nums {
		if j, ok := seen[target-x]; ok {
			return []int{j, i}
		}
		seen[x] = i
	}
	return nil
}
